package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A deterministic accelerated replay of a long playlist. Real-time hours of
// Twitch/Kick/YouTube and actual CDN retention are separate acceptance tests.
func TestSyntheticHLSStress240SegmentsWithTransientFailures(t *testing.T) {
	const segments = 240
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	retries := make(map[int]int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/long.m3u8" {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1000\n")
			for i := 0; i < segments; i++ {
				fmt.Fprintf(w, "#EXTINF:2,\n/%d.ts\n", 1000+i)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
			return
		}
		s := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".ts")
		i, e := strconv.Atoi(s)
		if e != nil || i < 1000 || i >= 1000+segments {
			http.NotFound(w, r)
			return
		}
		i -= 1000
		mu.Lock()
		retries[i]++
		attempt := retries[i]
		mu.Unlock()
		// A few segments need two retries; returning HTTP 200 for everything
		// else makes ordering and duplicate detection deterministic.
		if i > 0 && i%29 == 0 && attempt <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write(fixture)
	}))
	defer srv.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 15
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	result, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/long.m3u8"}, Channel{URL: srv.URL}, settings, filepath.Join(root, "long-recording"), 1, map[uint64]bool{}, nil, nil, &segmentContinuity{})
	if err != nil || !result.Ended || result.Segments != segments || result.ResumeReady || result.BoundaryReason != "" {
		t.Fatalf("synthetic recovery failed: %+v err=%v", result, err)
	}
	output, err := os.ReadFile(result.Part.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(output) != len(fixture)*segments {
		t.Fatalf("out-of-order/missing bytes: got %d want %d", len(output), len(fixture)*segments)
	}
	for i := 0; i < segments; i++ {
		if !bytes.Equal(output[i*len(fixture):(i+1)*len(fixture)], fixture) {
			t.Fatalf("segment %d corrupt or out of order", i)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 29; i < segments; i += 29 {
		if retries[i] < 3 {
			t.Fatalf("segment %d not retried, attempts=%d", i, retries[i])
		}
	}
	if _, e := os.Stat(filepath.Join(workDirFor(filepath.Join(root, "long-recording")), "part-0002.ts")); !os.IsNotExist(e) {
		t.Fatalf("unexpected rotated source: %v", e)
	}
}
