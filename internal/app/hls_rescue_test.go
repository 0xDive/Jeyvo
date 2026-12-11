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
	"time"
)

// The older descriptor can disappear from the live window before its CDN edge
// becomes healthy. An updated, signed descriptor for the SAME sequence must
// be used before committing later sequences.
func TestSegmentRescueRefreshesURLPreservesByteOrder(t *testing.T) {
	ts, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			n := polls.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n")
			if n == 1 {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n#EXTINF:2,\n/expired.ts\n")
			} else {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:101\n#EXTINF:2,\n/fresh.ts\n#EXTINF:2,\n/102.ts\n#EXT-X-ENDLIST\n")
			}
		case "/expired.ts":
			http.Error(w, "temporarily unavailable", 503)
		case "/100.ts", "/fresh.ts", "/102.ts":
			w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 12
	tracker := &segmentContinuity{}
	seqs := []uint64{}
	tracker.onCommitted = func(s Segment, part int, skipped uint64) { seqs = append(seqs, s.Sequence) }
	result, err := capturePart(context.Background(), server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, filepath.Join(root, "capture"), 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !result.Ended || result.Segments != 3 {
		t.Fatalf("capture: %+v, err=%v", result, err)
	}
	if tracker.missing != 0 || tracker.recovered != 1 || tracker.retries < 2 {
		t.Fatalf("continuity: %+v", tracker)
	}
	if fmt.Sprint(seqs) != "[100 101 102]" {
		t.Fatalf("incorrect append order: %v", seqs)
	}
	b, err := os.ReadFile(result.Part.Path)
	if err != nil || len(b) != 3*len(ts) {
		t.Fatalf("bad saved bytes: %v %d", err, len(b))
	}
}

func TestRescueExhaustionSplitsPartAndCountsMissingExactlyOnce(t *testing.T) {
	ts, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			n := polls.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n")
			if n == 1 {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n#EXTINF:2,\n/101.ts\n")
			} else {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:102\n#EXTINF:2,\n/102.ts\n#EXT-X-ENDLIST\n")
			}
		case "/101.ts":
			http.Error(w, "expired", 404)
		case "/100.ts", "/102.ts":
			w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 12
	stem := filepath.Join(root, "lost")
	seen := map[uint64]bool{}
	tracker := &segmentContinuity{}
	ctx, cancel := context.WithTimeout(context.Background(), 17*time.Second)
	defer cancel()
	first, err := capturePart(ctx, server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, stem, 1, seen, nil, nil, tracker)
	if err != errDiscontinuity || first.Segments != 1 || tracker.missing != 1 || !seen[101] {
		t.Fatalf("first: %+v err=%v tracking=%+v seen=%v", first, err, tracker, seen)
	}
	if len(first.MissingHLSDetails) != 1 || first.MissingHLSDetails[0].Sequence != 101 || first.MissingHLSDetails[0].Polls < maxSegmentRescuePolls {
		t.Fatalf("abandoned segment has no actionable diagnostic: %+v", first.MissingHLSDetails)
	}
	second, err := capturePart(ctx, server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, stem, 2, seen, nil, nil, tracker)
	if err != nil || !second.Ended || second.Segments != 1 || tracker.missing != 1 || tracker.pendingMissing != 0 {
		t.Fatalf("second: %+v err=%v tracking=%+v", second, err, tracker)
	}
	if tracker.recovered != 0 || tracker.retries < 4 {
		t.Fatalf("unexpected retry statistics: %+v", tracker)
	}
	if filepath.Ext(first.Part.Path) != ".ts" || !strings.Contains(second.Part.Path, "part-0002") {
		t.Fatalf("part isolation: %s, %s", first.Part.Path, second.Part.Path)
	}
	for _, file := range []string{first.Part.Path, second.Part.Path} {
		bytes, _ := os.ReadFile(file)
		if len(bytes) != len(ts) {
			t.Fatalf("bad part %s", file)
		}
	}
}

func TestAbandonedSegmentGapSurvivesAdvertisement(t *testing.T) {
	tracker := &segmentContinuity{}
	tracker.observe(10)
	if got := tracker.abandon(11); got != 1 {
		t.Fatal(got)
	}
	tracker.observeAd(12)
	if tracker.pendingMissing != 1 || tracker.missing != 1 {
		t.Fatalf("lost segment cleared by ad %+v", tracker)
	}
	if got := tracker.observe(13); got != 1 || tracker.missing != 1 || tracker.pendingMissing != 0 {
		t.Fatalf("expected single persisted gap got %d %+v", got, tracker)
	}
}

// A stale CDN edge may serve an older, previously unobserved segment together
// with an obsolete ENDLIST. Neither may roll back a running capture.
func TestStaleHLSManifestDoesNotAppendOlderBytesOrEndCapture(t *testing.T) {
	ts, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var polls, staleReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			n := polls.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n")
			switch n {
			case 1:
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:101\n#EXTINF:2,\n/101.ts\n")
			case 2:
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n#EXT-X-ENDLIST\n")
			default:
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:102\n#EXTINF:2,\n/102.ts\n#EXT-X-ENDLIST\n")
			}
		case "/100.ts":
			staleReads.Add(1)
			w.Write(ts)
		case "/101.ts", "/102.ts":
			w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 8
	var seqs []uint64
	counter := &segmentContinuity{onCommitted: func(s Segment, part int, skipped uint64) {
		seqs = append(seqs, s.Sequence)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	result, err := capturePart(ctx, server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, filepath.Join(root, "stale"), 1, map[uint64]bool{}, nil, nil, counter)
	if err != nil || !result.Ended || result.Segments != 2 {
		t.Fatalf("capture %+v, err=%v", result, err)
	}
	if staleReads.Load() != 0 || fmt.Sprint(seqs) != "[101 102]" {
		t.Fatalf("stale bytes appended, reads=%d seqs=%v", staleReads.Load(), seqs)
	}
}
