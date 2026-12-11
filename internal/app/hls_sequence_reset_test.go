package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A live platform can reset HLS MEDIA-SEQUENCE without changing its URL.
// The recorder must seal the original bytes, then permit a fresh cursor.
func TestHLSSequenceRestartMakesNewPart(t *testing.T) {
	var playlists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			b := make([]byte, 188)
			b[0], b[1], b[2], b[3] = 0x47, 0x1f, 0xff, 0x10
			_, _ = w.Write(b)
			return
		}
		i := playlists.Add(1)
		first, count, end := 1, 3, ""
		if i == 1 {
			first = 100
		}
		if i >= 5 {
			count = 4
			end = "#EXT-X-ENDLIST\n"
		}
		var body strings.Builder
		fmt.Fprintf(&body, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:%d\n", first)
		for n := 0; n < count; n++ {
			fmt.Fprintf(&body, "#EXTINF:1.0,\n/seg-%d.ts\n", first+n)
		}
		body.WriteString(end)
		_, _ = w.Write([]byte(body.String()))
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "test-record")
	if err := os.MkdirAll(filepath.Dir(stem), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	info := StreamInfo{MediaURL: srv.URL + "/playlist.m3u8"}
	channel := Channel{URL: "https://kick.com/test", Name: "test"}
	settings := Settings{StallTimeout: 20}
	seen := map[uint64]bool{}
	continuity := &segmentContinuity{}
	result, err := capturePart(ctx, srv.Client(), info, channel, settings, stem, 1, seen, nil, nil, continuity)
	if !errors.Is(err, errHLSSequenceReset) {
		t.Fatalf("expected reset, got %v after %d playlists", err, playlists.Load())
	}
	if result.Segments != 3 || result.Part.Path == "" {
		t.Fatalf("initial segments not preserved: %+v", result)
	}
	if _, err := os.Stat(result.Part.Path); err != nil {
		t.Fatalf("first part lost: %v", err)
	}
	// Manager reset policy retains cumulative counters but clears the old cursor.
	clear(seen)
	continuity.started = false
	continuity.last = 0
	next, err := capturePart(ctx, srv.Client(), info, channel, settings, stem, 2, seen, nil, nil, continuity)
	if err != nil || !next.Ended || next.Segments != 4 {
		t.Fatalf("new timeline was not saved: result=%+v err=%v", next, err)
	}
	if next.Part.Path == result.Part.Path {
		t.Fatal("appended new timeline to old file")
	}
	if _, err := os.Stat(next.Part.Path); err != nil {
		t.Fatal(err)
	}
	if continuity.missing != 0 {
		t.Fatal("fake gap was counted after sequence reset")
	}
}
