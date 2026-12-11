package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/hlssim"
)

func TestHLSLabAdvertBreakAndReconnect(t *testing.T) {
	fixture, e := os.ReadFile("testdata/avc_aac.ts")
	if e != nil {
		t.Fatal(e)
	}
	for _, tt := range []struct {
		mode    hlssim.Mode
		wantAds bool
	}{
		{hlssim.Ads, true}, {hlssim.Drop, false}, {hlssim.Reconnect, false},
	} {
		t.Run(string(tt.mode), func(t *testing.T) {
			sim := &hlssim.Server{Mode: tt.mode, Segment: fixture}
			server := httptest.NewServer(sim.Handler())
			defer server.Close()
			root := t.TempDir()
			settings := defaultSettings(root)
			settings.RecordingsDir = root
			settings.MinFreeGB = 0
			stem := filepath.Join(root, "test")
			info := StreamInfo{MediaURL: server.URL + "/live.m3u8", Live: true}
			ch := Channel{ID: "lab", URL: server.URL + "/live.m3u8", Name: "lab"}
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			seen := map[uint64]bool{}
			tracking := &segmentContinuity{}
			var downloaded int
			var adCount int
			end := false
			for part := 1; part <= 6 && !end; part++ {
				res, err := capturePart(ctx, server.Client(), info, ch, settings, stem, part, seen, func(p Part) {}, func(seg Segment) { adCount++ }, tracking)
				if res.Part.Bytes > 0 {
					downloaded++
				}
				if err != nil && !errors.Is(err, errDiscontinuity) && tt.mode != hlssim.Reconnect {
					t.Fatalf("capture failed: %v", err)
				}
				if res.Ended {
					end = true
				}
			}
			if !end {
				t.Fatal("stream did not reach ENDLIST")
			}
			if downloaded == 0 {
				t.Fatal("no media recorded")
			}
			if tt.wantAds && adCount == 0 {
				t.Fatal("advertisements not detected")
			}
			if tt.mode == hlssim.Ads {
				for _, id := range sim.Downloaded() {
					if id == 100 || id == 101 || id == 104 {
						t.Fatalf("advert downloaded: %d", id)
					}
				}
			}
			if tt.mode == hlssim.Drop && tracking.missing == 0 {
				t.Fatal("missing segment not accounted for")
			}
		})
	}
}
