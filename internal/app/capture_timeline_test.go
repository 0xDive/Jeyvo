package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCaptureTimelineCommitOnlyAndExactWallClockGap(t *testing.T) {
	base := time.Date(2026, 10, 20, 13, 0, 0, 0, time.UTC)
	root := t.TempDir()
	rec := Record{ID: "timeline430", OutputStem: filepath.Join(root, "vod"), StartedAt: base}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	track := &segmentContinuity{}
	track.onCommitted = func(seg Segment, part int, missing uint64) {
		if err := writer.recordCommitted(seg, part, missing); err != nil {
			t.Error(err)
		}
	}
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			polls++
			manifest := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXT-X-PROGRAM-DATE-TIME:2026-10-20T13:00:01Z\n#EXTINF:2,\n/a.ts\n"
			if polls > 1 {
				// A missed sequence and a PDT jump. There are no video bytes
				// representing the missing 8 seconds.
				manifest = "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:102\n#EXT-X-PROGRAM-DATE-TIME:2026-10-20T13:00:11Z\n#EXTINF:2,\n/b.ts\n#EXT-X-ENDLIST\n"
			}
			_, _ = fmt.Fprint(w, manifest)
		case "/a.ts", "/b.ts":
			_, _ = w.Write(fixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := defaultSettings(root)
	settings.RecordingsDir = root
	settings.StallTimeout = 10
	ch := Channel{ID: "timeline", Name: "timeline", URL: srv.URL + "/live.m3u8", Enabled: true}
	info := StreamInfo{MediaURL: srv.URL + "/live.m3u8", Live: true}
	res, err := capturePart(context.Background(), srv.Client(), info, ch, settings, rec.OutputStem, 1, map[uint64]bool{}, nil, nil, track)
	if err != nil || !res.Ended || res.Segments != 2 {
		t.Fatalf("capture: %+v: %v", res, err)
	}
	if track.missing != 1 {
		t.Fatalf("wrong missing count: %+v", track)
	}
	if err := writer.close(); err != nil {
		t.Fatal(err)
	}
	got, err := readCaptureTimeline(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || !got.AutoSync || got.Coverage != 1 || got.Segments != 2 || got.DurationSeconds != 4 {
		t.Fatalf("unexpected capture index: %+v", got)
	}
	if got.MissingSegments != 1 || got.GapCount != 1 || len(got.Gaps) != 1 || got.Gaps[0].Seconds != 8 || got.Gaps[0].AtSeconds != 2 || got.Gaps[0].Reason != "missing_segments" {
		t.Fatalf("missing gap not precisely located: %+v", got)
	}
	if len(got.Anchors) != 2 || got.Anchors[0].ChatSeconds != 1 || got.Anchors[0].AtSeconds != 0 || got.Anchors[1].ChatSeconds != 11 || got.Anchors[1].AtSeconds != 2 {
		t.Fatalf("wrong piecewise alignment: %+v", got.Anchors)
	}
	f, err := os.Open(captureTimelinePath(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var one, two captureTimelineSegment
	dec := json.NewDecoder(f)
	if err := dec.Decode(&one); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&two); err != nil {
		t.Fatal(err)
	}
	if one.Sequence != 100 || two.Sequence != 102 || one.Missing != 0 || two.Missing != 1 || two.MediaStart != 2 {
		t.Fatalf("committed index mismatch: %+v %+v", one, two)
	}
}

func TestCaptureTimelineNoPDTMeansNoInventedDuration(t *testing.T) {
	root := t.TempDir()
	rec := Record{OutputStem: filepath.Join(root, "vod"), StartedAt: time.Now()}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.recordCommitted(Segment{Sequence: 40, Duration: 2}, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := writer.recordCommitted(Segment{Sequence: 43, Duration: 2}, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := writer.close(); err != nil {
		t.Fatal(err)
	}
	got, err := readCaptureTimeline(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.AutoSync || got.Coverage != 0 || len(got.Anchors) != 0 || len(got.Gaps) != 1 || got.Gaps[0].Seconds != 0 || got.Gaps[0].MissingSegments != 2 {
		t.Fatalf("unknown duration was guessed: %+v", got)
	}
	if _, err := newCaptureTimelineWriter(rec); !os.IsExist(err) {
		t.Fatalf("timeline overwritten by O_EXCL: %v", err)
	}
}

func TestCaptureTimelineHTTPAndSidecars(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "t430", "done", "record.mp4")
	rec := st.read().Recordings[0]
	rec.OutputStem = filepath.Join(root, "video")
	rec.StartedAt = time.Date(2026, 10, 20, 13, 0, 0, 0, time.UTC)
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	path := "/api/recordings/t430/capture-timeline"
	status, body := requestLibrary44(t, srv.URL, "GET", path, "")
	if status != 200 || body["available"] != false {
		t.Fatalf("old recording must be compatible: %d %+v", status, body)
	}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	writer.recordCommitted(Segment{Sequence: 1, Duration: 2, ProgramDate: rec.StartedAt}, 1, 0)
	if err := writer.close(); err != nil {
		t.Fatal(err)
	}
	status, body = requestLibrary44(t, srv.URL, "GET", path, "")
	if status != 200 || body["available"] != true || body["segments"] != float64(1) {
		t.Fatalf("record timeline API: %d %+v", status, body)
	}
	status, _ = requestLibrary44(t, srv.URL, "GET", "/api/recordings/other/capture-timeline", "")
	if status != 404 {
		t.Fatalf("unknown record id accepted: %d", status)
	}
	for _, sidecar := range recordSidecars(rec) {
		if sidecar == captureTimelinePath(rec) {
			goto sidecarFound
		}
	}
	t.Fatal("timeline missing from deletion, trash and backup inventory")
sidecarFound:
	status, _ = requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/t430", `{"mode":"trash"}`)
	if status != 200 {
		t.Fatalf("trash rejected: %d", status)
	}
	if _, err := os.Stat(captureTimelinePath(rec)); !os.IsNotExist(err) {
		t.Fatalf("timeline not moved to trash: %v", err)
	}
	status, _ = requestLibrary44(t, srv.URL, "POST", "/api/trash/t430/restore", `{}`)
	if status != 200 {
		t.Fatalf("restore rejected: %d", status)
	}
	if restored, err := readCaptureTimeline(rec); err != nil || restored.Segments != 1 {
		t.Fatalf("timeline not restored: %+v %v", restored, err)
	}
}

func TestCaptureTimelineSecurity(t *testing.T) {
	root := t.TempDir()
	rec := Record{OutputStem: filepath.Join(root, "vod"), StartedAt: time.Now()}
	path := captureTimelinePath(rec)
	if err := os.Symlink(filepath.Join(t.TempDir(), "other"), path); err == nil {
		if _, err := readCaptureTimeline(rec); err == nil {
			t.Fatal("index followed symlink")
		}
		if _, err := newCaptureTimelineWriter(rec); err == nil {
			t.Fatal("writer followed symlink")
		}
	}
	_ = os.Remove(path)
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", captureTimelineMaxBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCaptureTimeline(rec); err == nil {
		t.Fatal("oversized index accepted")
	}
	if captureTimelinePath(Record{OutputStem: "relative"}) != "" {
		t.Fatal("relative path allowed")
	}
}
