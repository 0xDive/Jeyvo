package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/capturestore"
)

func TestSegmentRetryTransientAndPermanent(t *testing.T) {
	const good = "complete segment data"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			http.Error(w, "try again", http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, good)
	}))
	defer srv.Close()
	var counter segmentContinuity
	result, err := getSegmentWithRetry(context.Background(), srv.Client(), Segment{URL: srv.URL}, "", &counter)
	if err != nil || string(result) != good || calls.Load() != 3 || counter.retries != 2 || counter.recovered != 1 {
		t.Fatalf("retry result %q, %v; count %+v; calls %d", result, err, counter, calls.Load())
	}
	var rejected atomic.Int32
	noAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rejected.Add(1); http.Error(w, "forbidden", 403) }))
	defer noAuth.Close()
	_, err = getSegmentWithRetry(context.Background(), noAuth.Client(), Segment{URL: noAuth.URL}, "", &counter)
	var status *hlsHTTPError
	if !errors.As(err, &status) || status.Code != 403 || rejected.Load() != 1 {
		t.Fatalf("403 must not retry: %v calls=%d", err, rejected.Load())
	}
}

func TestRetryCancelledDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	visited := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case visited <- struct{}{}:
		default:
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	finished := make(chan error, 1)
	go func() {
		_, err := getSegmentWithRetry(ctx, srv.Client(), Segment{URL: srv.URL}, "", nil)
		finished <- err
	}()
	select {
	case <-visited:
	case <-time.After(time.Second):
		t.Fatal("first request did not arrive")
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt retry")
	}
}

func TestContentRangeValidation(t *testing.T) {
	br := &ByteRange{Offset: 100, Length: 5}
	for _, tc := range []struct {
		header string
		valid  bool
	}{
		{"bytes 100-104/300", true}, {"bytes 100-104/*", true},
		{"bytes 99-103/300", false}, {"bytes 100-105/300", false},
		{"bytes 100-104/104", false}, {"bytes 100-104/nope", false}, {"", false},
	} {
		if got := contentRangeMatches(tc.header, br); got != tc.valid {
			t.Errorf("range %q: %v", tc.header, got)
		}
	}
	for _, tc := range []struct {
		header string
		status int
		ok     bool
	}{
		{"bytes 100-104/300", 206, true}, {"bytes 101-105/300", 206, false}, {"", 206, false}, {"", 200, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "bytes=100-104" {
				t.Errorf("wrong request %q", r.Header.Get("Range"))
			}
			if tc.header != "" {
				w.Header().Set("Content-Range", tc.header)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte("12345"))
		}))
		data, err := getBytes(context.Background(), srv.Client(), srv.URL, "", br, 100)
		srv.Close()
		if (err == nil) != tc.ok || (err == nil && !bytes.Equal(data, []byte("12345"))) {
			t.Fatalf("%+v result %q %v", tc, data, err)
		}
	}
}

func testBox(typ string, data []byte) []byte {
	result := make([]byte, 8+len(data))
	binary.BigEndian.PutUint32(result[:4], uint32(len(result)))
	copy(result[4:8], typ)
	copy(result[8:], data)
	return result
}

func TestCheckpointPreservesValidTSAndFMP4(t *testing.T) {
	ts, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	mp4 := append(testBox("ftyp", []byte("isom")), testBox("moov", []byte("fake"))...)
	mp4 = append(mp4, testBox("mdat", []byte("sample"))...)
	for _, tc := range []struct {
		ext  string
		good []byte
		bad  []byte
	}{
		{".ts", ts, []byte{0x47, 0x99, 0x42}},
		{".mp4", mp4, append([]byte{0, 0, 0, 20, 'm', 'd', 'a', 't'}, []byte("short")...)},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "part-0001"+tc.ext+".part")
			if err := os.WriteFile(file, append(append([]byte(nil), tc.good...), tc.bad...), 0600); err != nil {
				t.Fatal(err)
			}
			if err := saveSegmentCheckpoint(file, Part{Bytes: int64(len(tc.good)), Duration: 8.2}, 2, 18, 1); err != nil {
				t.Fatal(err)
			}
			if _, err := capturestore.RepairLegacyPart(file); err == nil {
				t.Fatal("should reject corrupt tail without changing bytes")
			}
			repaired, err := repairCheckpointTempFile(file)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(repaired)
			if err != nil || !bytes.Equal(data, tc.good) {
				t.Fatalf("prefix corrupted: %v size %d", err, len(data))
			}
			cp, err := loadSegmentCheckpoint(repaired)
			if err != nil || cp.Duration != 8.2 || cp.Missing != 1 {
				t.Fatalf("checkpoint %v %v", cp, err)
			}
		})
	}
}

func TestCheckpointNeverTruncatesWithoutValidMetadata(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "part-0001.ts.part")
	data := append(bytes.Repeat([]byte{0x47}, 188), []byte("garbage")...)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := repairCheckpointTempFile(file); err == nil {
		t.Fatal("missing checkpoint must not authorize truncation")
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(data, after) {
		t.Fatal("media changed")
	}
	if err := saveSegmentCheckpoint(file, Part{Bytes: 188, Duration: 4}, 1, 1, 0); err != nil {
		t.Fatal(err)
	}
	// Even a matching size is insufficient: every TS packet must be valid.
	data[0] = 0x00
	_ = os.WriteFile(file, data, 0600)
	if _, err := repairCheckpointTempFile(file); err == nil {
		t.Fatal("invalid media prefix was accepted")
	}
	after, _ = os.ReadFile(file)
	if !bytes.Equal(data, after) {
		t.Fatal("corrupt source changed")
	}
}

func TestFMP4InitAloneIsNotRecording(t *testing.T) {
	init := testBox("ftyp", []byte("isom"))
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXTINF:2,\n/seg1.m4s\n#EXT-X-ENDLIST\n")
		case "/init.mp4":
			_, _ = w.Write(init)
		default:
			n.Add(1)
			http.Error(w, "expired", 403)
		}
	}))
	defer srv.Close()
	count := 0
	stem := filepath.Join(t.TempDir(), "session")
	res, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{}, stem, 1, map[uint64]bool{}, func(Part) { count++ }, nil)
	if err == nil || !strings.Contains(err.Error(), "403") || res.Part.Path != "" || count != 0 || n.Load() != 1 {
		t.Fatalf("init-only was accepted %+v err=%v callbacks=%d calls=%d", res, err, count, n.Load())
	}
}

func TestCheckpointPrivacy(t *testing.T) {
	part := filepath.Join(t.TempDir(), "part-0001.ts.part")
	err := saveSegmentCheckpoint(part, Part{Bytes: 188, Duration: 2}, 1, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(checkpointFile(part))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"https://", "token", "password", "chat", "twitch"} {
		if strings.Contains(strings.ToLower(string(data)), s) {
			t.Fatalf("checkpoint leaks %s: %s", s, data)
		}
	}
}

// A failed media fetch must not advance seen or the continuity cursor.
// A renewed signed URL extends the same open source file with no repeated bytes.
func TestRecordingRecoversAfterCDN401Or403WithoutDuplicateSegment(t *testing.T) {
	ts, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	var segment2 atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/seg1.ts\n#EXTINF:2,\n/seg2.ts\n#EXT-X-ENDLIST\n")
		case "/seg1.ts":
			_, _ = w.Write(ts)
		case "/seg2.ts":
			if segment2.Add(1) == 1 {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	store, err := newStore(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m := newManager(ctx, store, srv.Client())
	ch := Channel{ID: "test", Name: "test", URL: srv.URL + "/live.m3u8", Enabled: true}
	w := &worker{channel: ch}
	m.workers[ch.ID] = w
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8", Title: "integration test"}
	m.testProbe = func(context.Context, Channel) (StreamInfo, error) { return info, nil }
	settings := defaultSettings(filepath.Join(dir, "state"))
	settings.RecordingsDir = filepath.Join(dir, "output")
	settings.MinFreeGB = 0
	settings.StallTimeout = 15
	m.recordSession(ctx, w, info, settings)
	recs := store.read().Recordings
	if len(recs) != 1 {
		t.Fatalf("wanted one recording, got %d", len(recs))
	}
	rec := recs[0]
	if rec.Reconnects != 1 || rec.Status != "finalizing" || rec.MissingSegments != 0 || len(rec.Files) != 1 || rec.Bytes != int64(len(ts))*2 || segment2.Load() != 2 {
		t.Fatalf("record did not resume correctly: %+v, seg2=%d", rec, segment2.Load())
	}
	for _, part := range rec.Files {
		data, err := os.ReadFile(part.Path)
		if err != nil || !bytes.Equal(append(append([]byte(nil), ts...), ts...), data) {
			t.Fatalf("part %s mismatch: %v size %d", part.Path, err, len(data))
		}
	}
}
