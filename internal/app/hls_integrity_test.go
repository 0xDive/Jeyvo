package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHLSBrokenHTTP200SegmentIsRetriedNotWritten(t *testing.T) {
	ts, err := os.ReadFile("testdata/valid_mpegts_455.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateTransportSegment(ts); err != nil {
		t.Fatalf("healthy fixture: %v", err)
	}
	bad := append([]byte(nil), ts...)
	bad[188] = 0x00 // Second transport packet lost sync, but first still looks valid.
	if err := validateTransportSegment(bad); err == nil {
		t.Fatal("corrupt TS accepted")
	}
	if err := validateTransportSegment(ts[:len(ts)-4]); err == nil {
		t.Fatal("truncated TS accepted")
	}
	var polls, corruptGets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.m3u8":
			polls.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n#EXTINF:2,\n/101.ts\n#EXTINF:2,\n/102.ts\n#EXT-X-ENDLIST\n")
		case "/101.ts":
			if corruptGets.Add(1) == 1 {
				_, _ = w.Write(bad)
			} else {
				_, _ = w.Write(ts)
			}
		case "/100.ts", "/102.ts":
			_, _ = w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 20
	tracker := &segmentContinuity{}
	var committed []uint64
	tracker.onCommitted = func(seg Segment, _ int, _ uint64) { committed = append(committed, seg.Sequence) }
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/index.m3u8"}, Channel{URL: srv.URL}, settings, filepath.Join(root, "capture"), 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !result.Ended || result.Segments != 3 {
		t.Fatalf("capture: result=%+v err=%v", result, err)
	}
	if tracker.missing != 0 || tracker.retries == 0 || tracker.recovered == 0 {
		t.Fatalf("segment health counters not updated: %+v", tracker)
	}
	// The corrupt HTTP 200 is retried inside the fragment downloader, without
	// requiring a second fetch of an otherwise unchanged playlist.
	if corruptGets.Load() < 2 || polls.Load() < 1 {
		t.Fatalf("corrupt payload not retried: gets=%d polls=%d", corruptGets.Load(), polls.Load())
	}
	if fmt.Sprint(committed) != "[100 101 102]" {
		t.Fatalf("sequence order: %v", committed)
	}
	stored, err := os.ReadFile(result.Part.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(ts)*3 || strings.Contains(string(stored), string(bad[:188+4])) {
		t.Fatalf("bad TS committed, length=%d", len(stored))
	}
	// Continuity counters may restart at each HTTP HLS segment boundary.
	// Validate one saved download at a time, not three concatenated streams.
	for i := 0; i < 3; i++ {
		if err := validateTransportSegment(stored[i*len(ts) : (i+1)*len(ts)]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueueRecoveryGPUForFinishedSingleMP(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	input := filepath.Join(root, "archive", "broken.mp4")
	if err := os.MkdirAll(filepath.Dir(input), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("MP4 media under repair"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "gpu-mp4", Name: "MP4", Status: "incomplete", Files: []Part{{Path: input, Bytes: 22}}}); err != nil {
		t.Fatal(err)
	}
	code, body := requestLibrary44(t, srv.URL, "POST", "/api/recordings/gpu-mp4/recover", `{"encoder":"h264_nvenc"}`)
	if code != 202 {
		t.Fatalf("GPU recovery rejected: HTTP %d, %v", code, body)
	}
	jobs := mgr.queue.List()
	if len(jobs) != 1 || !strings.Contains(jobs[0].Body, "h264_nvenc") {
		t.Fatalf("wrong enqueued job: %+v", jobs)
	}
}
