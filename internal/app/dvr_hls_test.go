package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeDVR452Fixture(t *testing.T, format string) (Record, []byte, []byte) {
	t.Helper()
	root := t.TempDir()
	stem := filepath.Join(root, "stream")
	dir := workDirFor(stem)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	suffix := "ts"
	first := []byte("first-segment-as-committed")
	second := []byte("second-segment-from-disk")
	prefix := []byte{}
	seg := Segment{Duration: 2, Sequence: 1}
	if format == "mp4" {
		suffix = "mp4"
		prefix = []byte("init-mp4-box")
		seg.Map = &MapInfo{URI: "https://example.test/init"}
	}
	path := filepath.Join(dir, "part-0001."+suffix+".part")
	if err := os.WriteFile(path, append(append(append([]byte{}, prefix...), first...), second...), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "dvr452", Status: "recording", OutputStem: stem, StartedAt: time.Now().UTC(), Files: []Part{{Path: path, Bytes: int64(len(prefix) + len(first) + len(second)), Duration: 4}}}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	seg.savedByteOffset = int64(len(prefix))
	seg.savedByteLength = int64(len(first))
	if err = writer.recordCommitted(seg, 1, 0); err != nil {
		t.Fatal(err)
	}
	seg.Sequence = 2
	seg.savedByteOffset += int64(len(first))
	seg.savedByteLength = int64(len(second))
	if err = writer.recordCommitted(seg, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err = writer.close(); err != nil {
		t.Fatal(err)
	}
	return rec, first, second
}
func TestDVRHLSHTTPZeroCopyCommittedSegments(t *testing.T) {
	store, _, server, _ := deleteFixture(t)
	rec, first, second := makeDVR452Fixture(t, "ts")
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	get := func(method, path, rangeHdr string) (int, http.Header, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, nil)
		if rangeHdr != "" {
			req.Header.Set("Range", rangeHdr)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, res.Header, data
	}
	code, _, response := get("GET", "/api/dvr/dvr452", "")
	if code != 200 {
		t.Fatalf("dvr state failed %d %s", code, response)
	}
	var state map[string]any
	if err := json.Unmarshal(response, &state); err != nil {
		t.Fatal(err)
	}
	if state["mode"] != "hls_continuous" || state["playlist_url"] != "/api/dvr/dvr452/hls/index.m3u8" {
		t.Fatalf("wrong mode: %+v", state)
	}
	code, header, playlist := get("GET", "/api/dvr/dvr452/hls/index.m3u8", "")
	if code != 200 || header.Get("Content-Type") != "application/vnd.apple.mpegurl" || !strings.Contains(string(playlist), "#EXT-X-MEDIA-SEQUENCE:1") || strings.Count(string(playlist), "#EXTINF:") != 2 {
		t.Fatalf("bad HLS manifest %d %s", code, playlist)
	}
	if strings.Contains(string(playlist), "#EXT-X-PLAYLIST-TYPE:EVENT") {
		t.Fatal("cannot label a sliding playlist EVENT")
	}
	for i, want := range [][]byte{first, second} {
		path := fmt.Sprintf("/api/dvr/dvr452/hls/segment/%d.ts", i+1)
		code, _, body := get("GET", path, "")
		if code != 200 || !bytes.Equal(body, want) {
			t.Fatalf("segment %d (%d): %q", i, code, body)
		}
		code, _, body = get("GET", path, "bytes=1-3")
		if code != 206 || !bytes.Equal(body, want[1:4]) {
			t.Fatalf("range on segment %d: %d %q", i, code, body)
		}
		code, _, body = get("HEAD", path, "")
		if code != 200 || len(body) != 0 {
			t.Fatalf("HEAD leaked bytes: %d %q", code, body)
		}
	}
	code, _, _ = get("GET", "/api/dvr/dvr452/hls/segment/3.ts", "")
	if code != 404 {
		t.Fatalf("uncommitted segment served: %d", code)
	}
	raw, err := os.ReadFile(rec.Files[0].Path)
	if err != nil || !bytes.Equal(raw, append(append([]byte{}, first...), second...)) {
		t.Fatal("live source modified by DVR")
	}
}
func TestDVRHLSMP4MapAndTraversalProtection(t *testing.T) {
	rec, first, _ := makeDVR452Fixture(t, "mp4")
	idx, err := dvrHLSRows(rec)
	if err != nil {
		t.Fatal(err)
	}
	manifest, _, _ := dvrHLSManifest(rec.ID, idx)
	if !strings.Contains(manifest, `#EXT-X-MAP:URI="/api/dvr/dvr452/hls/init/1.mp4"`) || !strings.Contains(manifest, "/hls/segment/1.mp4") {
		t.Fatalf("fMP4 map missing %q", manifest)
	}
	raw, err := os.ReadFile(rec.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw[idx.Init[1]:idx.Init[1]+int64(len(first))], first) {
		t.Fatal("invalid segment boundaries")
	}
	rec.Files[0].Path = filepath.Join(t.TempDir(), "part-0001.mp4.part")
	if _, err = dvrHLSRows(rec); err == nil {
		t.Fatal("external source path allowed")
	}
	rec, _, _ = makeDVR452Fixture(t, "ts")
	target := filepath.Join(t.TempDir(), "capture.ts")
	os.WriteFile(target, []byte("malicious"), 0600)
	os.Remove(rec.Files[0].Path)
	if err = os.Symlink(target, rec.Files[0].Path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err = dvrHLSRows(rec); err != nil { // index may be read but serving must reject symlink
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/dvr/dvr452/hls/segment/1.ts", nil)
	rr := httptest.NewRecorder()
	dvrServeSection(rr, req, rec.Files[0].Path, 0, 10, "video/mp2t")
	if rr.Code != 404 {
		t.Fatalf("symlink served as source: %d", rr.Code)
	}
}
func TestDVRPlaylistSlidingWindowAndOldIndexFallback(t *testing.T) {
	entries := make([]captureTimelineSegment, 2300)
	for i := range entries {
		entries[i] = captureTimelineSegment{Version: 1, Part: 1, Container: "ts", ByteOffset: int64(188 * i), ByteLength: 188, Duration: 1, MediaStart: float64(i), Sequence: uint64(i + 1)}
	}
	idx := dvrHLSIndex{Rows: entries, First: 1, Live: true}
	manifest, start, end := dvrHLSManifest("dvr452", idx)
	if start < 1090 || end != 2300 {
		t.Fatalf("unbounded live window: %.2f-%.2f", start, end)
	}
	if strings.Count(manifest, "#EXTINF:") > 1600 || strings.Count(manifest, "#EXTINF:") < 1100 {
		t.Fatal("playlist window is not bounded")
	}
	if strings.Contains(manifest, "#EXT-X-ENDLIST") {
		t.Fatal("active capture appears ended")
	}
	idx.Live = false
	manifest, _, _ = dvrHLSManifest("dvr452", idx)
	if !strings.Contains(manifest, "#EXT-X-ENDLIST") {
		t.Fatal("completed HLS must end")
	}
	rec, _, _ := makeDVR452Fixture(t, "ts")
	data, err := os.ReadFile(captureTimelinePath(rec))
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte(`"byte_length":`), []byte(`"outdated_byte_length":`))
	if err = os.WriteFile(captureTimelinePath(rec), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = dvrHLSRows(rec); err == nil {
		t.Fatal("legacy index is not eligible for zero-copy playback")
	}
}

// End-to-end: a real H.264/AAC fMP4 capture is republished as a DVR playlist
// with byte-accurate initialization and fragments. FFprobe must decode the
// resulting HTTP playlist, not just parse text or receive arbitrary bytes.
func TestDVRRealFMP4PlaylistThroughFFprobe(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("FFprobe not installed")
	}
	store, _, server, _ := deleteFixture(t)
	stem := filepath.Join(t.TempDir(), "real-hls")
	folder := workDirFor(stem)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "part-0001.mp4.part")
	input := filepath.Join("testdata", "fmp4build")
	init, err := os.ReadFile(filepath.Join(input, "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	video := append([]byte(nil), init...)
	fragments := make([][]byte, 4)
	for i := range fragments {
		fragments[i], err = os.ReadFile(filepath.Join(input, fmt.Sprintf("%03d.m4s", i)))
		if err != nil {
			t.Fatal(err)
		}
		video = append(video, fragments[i]...)
	}
	if err := os.WriteFile(path, video, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "fmp4_452", Status: "done", OutputStem: stem, StartedAt: time.Now().UTC(), Files: []Part{{Path: path, Duration: 4, Bytes: int64(len(video))}}}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	pos := int64(len(init))
	for i, frag := range fragments {
		seg := Segment{Duration: 1, Sequence: uint64(i + 1), Map: &MapInfo{URI: "https://test.invalid/init.mp4"}, savedByteOffset: pos, savedByteLength: int64(len(frag))}
		if err := writer.recordCommitted(seg, 1, 0); err != nil {
			t.Fatal(err)
		}
		pos += int64(len(frag))
	}
	if err := writer.close(); err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", server.URL+"/api/dvr/fmp4_452/hls/index.m3u8")
	codecs, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("FFprobe cannot read the generated HTTP DVR playlist: %v\n%s", err, codecs)
	}
	if !bytes.Contains(codecs, []byte("h264")) || !bytes.Contains(codecs, []byte("aac")) {
		t.Fatalf("expected H264 and AAC from the DVR playlist, got %s", codecs)
	}
}

func TestDVRRealTSSegmentThroughFFprobe(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("FFprobe not installed")
	}
	store, _, server, _ := deleteFixture(t)
	stem := filepath.Join(t.TempDir(), "real-ts")
	folder := workDirFor(stem)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	media, err := os.ReadFile(filepath.Join("testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "part-0001.ts.part")
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "ts_452", Status: "done", OutputStem: stem, StartedAt: time.Now().UTC(), Files: []Part{{Path: path, Duration: 2, Bytes: int64(len(media))}}}
	writer, err := newCaptureTimelineWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	seg := Segment{Duration: 2, Sequence: 1, savedByteOffset: 0, savedByteLength: int64(len(media))}
	if err := writer.recordCommitted(seg, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := writer.close(); err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", server.URL+"/api/dvr/ts_452/hls/index.m3u8")
	codecs, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("FFprobe cannot read HLS TS playlist: %v\n%s", err, codecs)
	}
	if !bytes.Contains(codecs, []byte("h264")) || !bytes.Contains(codecs, []byte("aac")) {
		t.Fatalf("missing H264/AAC: %s", codecs)
	}
}
