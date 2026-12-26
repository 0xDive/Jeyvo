package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func TestFillOnlyMissingTwitchSegment(t *testing.T) {
	t.Run("inside TS", func(t *testing.T) { testFillMissingTwitch(t, false) })
	t.Run("between TS parts", func(t *testing.T) { testFillMissingTwitch(t, true) })
}
func testFillMissingTwitch(t *testing.T, split bool) {
	if _, err := locateFFmpeg(); err != nil {
		t.Skip("requires FFmpeg")
	}
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(root, "live")
	ts := vodTSFixture(t, "high_bframes")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := start.Add(4 * time.Second)
	src := stem + ".ts"
	size := int64(len(ts))
	rec := Record{ID: "live", Name: "example", TwitchLogin: "example", StartedAt: start, Platform: "Twitch", Status: "incomplete", OutputStem: stem, RecordingsRoot: root, Files: []Part{{Path: src, Duration: 4, Bytes: size * 2}}, MissingSegments: 1, ChatFile: stem + ".chat.jsonl"}
	rec.CaptureEndState = "incomplete"
	rec.Reason = "Пропущено сегментов HLS: 1"
	originalSize := 2 * size
	if split {
		rec.Files = []Part{{Path: src, Duration: 2, Bytes: size}, {Path: stem + "-2.ts", Duration: 2, Bytes: size}}
		originalSize = size
	} else {
		rec.SourceFiles = append([]Part(nil), rec.Files...)
		rec.Files[0].Path = stem + "-working.ts"
	}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(src, append(ts, ts...)[:originalSize], 0600); err != nil {
		t.Fatal(err)
	}
	if split {
		err = os.WriteFile(rec.Files[1].Path, ts, 0600)
	} else {
		err = os.Link(src, rec.Files[0].Path)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(rec.ChatFile, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(captureTimelinePath(rec))
	if err != nil {
		t.Fatal(err)
	}
	for i, date := range []*time.Time{&start, &later} {
		part, offset := 1, int64(i)*size
		if split {
			part = i + 1
			offset = 0
		}
		if err = json.NewEncoder(f).Encode(captureTimelineSegment{Version: 1, Part: part, MediaStart: float64(2 * i), Duration: 2, ProgramDate: date, Missing: uint64(i), ByteOffset: offset, ByteLength: size, Container: "ts"}); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	hits := 0
	owner := "other"
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "gql.twitch.tv":
			return testVODResponse(200, `{"data":{"user":{"videos":{"edges":[{"node":{"id":"123456789","createdAt":"2026-01-01T00:00:00Z","lengthSeconds":6}}]}},"videoPlaybackAccessToken":{"value":"token","signature":"sig"},"video":{"owner":{"login":"`+owner+`"},"createdAt":"2026-01-01T00:00:00Z"}}}`), nil
		case "usher.ttvnw.net":
			return testVODResponse(200, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:00Z\n#EXTINF:2,\nhttps://cdn.example.org/a.ts\n#EXTINF:2,\nhttps://cdn.example.org/b.ts\n#EXTINF:2,\nhttps://cdn.example.org/c.ts\n#EXT-X-ENDLIST\n"), nil
		case "cdn.example.org":
			if req.URL.Path != "/b.ts" {
				t.Errorf("unneeded download %s", req.URL.Path)
			}
			hits++
			return testVODResponse(200, string(ts)), nil
		}
		return testVODResponse(404, ""), nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, client)
	job := jobs.Job{ID: "fill_live", Kind: jobs.Repair, RecordID: "live", Body: `{"encoder":"auto","vod":"auto"}`}
	if err = m.runMediaJob(ctx, job); err == nil || hits != 0 {
		t.Fatalf("wrong channel: %v", err)
	}
	owner = "example"
	if err = m.runMediaJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	state := st.read()
	if hits != 1 || len(state.Recordings) != 2 {
		t.Fatalf("downloads=%d records=%d", hits, len(state.Recordings))
	}
	copy := state.Recordings[0]
	if copy.Status != "done" || !copy.Verification.FullyDecoded() || copy.DurationSeconds < 5.9 || copy.DurationSeconds > 6.3 || copy.RecoveredSegments != 1 || copy.ChatFile == rec.ChatFile || state.Recordings[1].MissingSegments != 1 {
		t.Fatalf("bad repair: %+v", copy)
	}
	timeline, err := readCaptureTimeline(copy)
	if err != nil || timeline.GapCount != 0 || timeline.DurationSeconds != 6 {
		t.Fatalf("timeline %+v: %v", timeline, err)
	}
	if err = m.runMediaJob(ctx, job); err == nil || len(st.read().Recordings) != 2 {
		t.Fatal("overwrote a successful recovery")
	}
	if hits != 1 {
		t.Fatal("duplicate job fetched more media")
	}
	if info, err := os.Stat(src); err != nil || info.Size() != originalSize {
		t.Fatal("original lost")
	}
}

func TestGapWindowRejectsUncoveredOrAd(t *testing.T) {
	start := time.Now()
	g := fillGap{start: start, end: start.Add(6 * time.Second)}
	for _, seg := range []Segment{{ProgramDate: start, Duration: 4}, {ProgramDate: start, Duration: 6, TwitchAd: true}, {ProgramDate: start.Add(time.Second), Duration: 6}} {
		if _, err := gapWindow(Playlist{Segments: []Segment{seg}}, start, g); err == nil {
			t.Fatalf("accepted %+v", seg)
		}
	}
	if _, err := twitchArchive("https://example.org/videos/1234567"); err == nil {
		t.Fatal("accepted foreign URL")
	}
}

func TestSmartSettingsAndDiskReserve(t *testing.T) {
	opts := snapshotProcessing(Settings{MinFreeGB: 41, VerifyMode: "smart"})
	if processingRuntime(opts).MinFreeGB != 41 {
		t.Fatal("reserve dropped")
	}
	r := Record{Files: []Part{{Path: "x.ts"}}}
	ok := mediaverify.Result{AudioSeconds: 100, VideoSeconds: 100}
	if needsFullDecode("smart", r, false, ok) || !needsFullDecode("full", r, false, ok) || !needsFullDecode("smart", r, true, ok) {
		t.Fatal("wrong decode policy")
	}
	r.MissingSegments = 26
	if !needsFullDecode("smart", r, false, ok) || needsFullDecode("fast", r, false, ok) {
		t.Fatal("wrong gap policy")
	}
}
func TestFillWithoutProgramDates(t *testing.T) {
	binary, err := locateFFmpeg()
	if err != nil {
		t.Skip("requires FFmpeg")
	}
	ctx := context.Background()
	dir := t.TempDir()
	cmd := backgroundCommandContext(ctx, binary, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25", "-f", "lavfi", "-i", "sine=sample_rate=48000", "-t", "6", "-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-c:a", "aac", "-f", "hls", "-hls_time", "2", "-hls_list_size", "0", "-hls_segment_filename", filepath.Join(dir, "%d.ts"), filepath.Join(dir, "list.m3u8"))
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, msg)
	}
	var p Playlist
	segments := make(map[string][]byte)
	for i := 0; i < 3; i++ {
		name := strconv.Itoa(i) + ".ts"
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		segments["/"+name] = data
		p.Segments = append(p.Segments, Segment{URL: "https://cdn.example.org/" + name, Duration: 2})
	}
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		return testVODResponse(200, string(segments[req.URL.Path])), nil
	})}
	file, err := os.CreateTemp(dir, "capture")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	a, b := segments["/0.ts"], segments["/2.ts"]
	if _, err = file.Write(append(a, b...)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	g := fillGap{start: start.Add(2 * time.Second), end: start.Add(4 * time.Second), before: captureTimelineSegment{Part: 1, Duration: 2, ByteLength: int64(len(a))}, after: captureTimelineSegment{Part: 1, Duration: 2, ByteOffset: int64(len(a)), ByteLength: int64(len(b))}}
	out, err := fetchGap(ctx, client, vodIdentity{URL: "https://www.twitch.tv/videos/123456789"}, nativeVODSource{Started: start}, p, g, []*os.File{file}, dir, 0, Settings{})
	if err != nil {
		t.Fatal(err)
	}
	found, err := videoKeys(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := videoKeys(ctx, filepath.Join(dir, "1.ts"))
	if err != nil || len(found) != len(want) || found[0].hash != want[0].hash {
		t.Fatalf("wrong keyframes: %v vs %v: %v", found, want, err)
	}
	g.after = g.before
	if _, err = alignGap(ctx, []*os.File{file}, g, out); err == nil {
		t.Fatal("accepted incorrect neighbours")
	}
}
