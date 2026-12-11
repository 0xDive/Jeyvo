package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const loggedGOAWAY4629 = `http2: server sent GOAWAY and closed the connection; LastStreamID=1943, ErrCode=NO_ERROR, debug=""`

type goawayRoundTripper4629 struct {
	base      http.RoundTripper
	manifests atomic.Int32
	remaining atomic.Int32
}

func (rt *goawayRoundTripper4629) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "live.m3u8") && rt.manifests.Add(1) > 1 {
		if n := rt.remaining.Add(-1); n >= 0 {
			return nil, errors.New(loggedGOAWAY4629)
		}
	}
	return rt.base.RoundTrip(req)
}

func TestGOAWAYFromIncidentIsTransientNotHLSDiscontinuity(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://cdn.example/path?sig=secret", Err: errors.New(loggedGOAWAY4629)}
	if !retryableSegmentError(err) || classifyCaptureFailure(err) != "network" {
		t.Fatalf("HTTP2 GOAWAY treated as a fatal media error: %v", err)
	}
	for _, raw := range []string{
		"http2: client connection lost",
		"stream error: stream ID 7; REFUSED_STREAM",
	} {
		if !retryableSegmentError(fmt.Errorf("%s", raw)) {
			t.Fatalf("retry-safe HTTP2 transport error not classified: %s", raw)
		}
	}
	if retryableSegmentError(errors.New("http2: bogus frame size")) || retryableSegmentError(context.Canceled) {
		t.Fatal("unsafe HTTP2/cancelled request was retried")
	}
}

func TestGOAWAYManifestDoesNotRotateCommittedSource(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var manifestOK atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			n := manifestOK.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n")
			if n > 1 {
				fmt.Fprint(w, "#EXTINF:2,\n/101.ts\n#EXT-X-ENDLIST\n")
			}
		case "/100.ts", "/101.ts":
			w.Write(fixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	rt := &goawayRoundTripper4629{base: server.Client().Transport}
	rt.remaining.Store(3) // exhaust normal playlist retries once
	client := &http.Client{Transport: rt}
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 12
	stem := filepath.Join(root, "record")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result, err := capturePart(ctx, client, StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, stem, 1, map[uint64]bool{}, nil, nil, &segmentContinuity{})
	if err != nil || !result.Ended || result.Segments != 2 || result.ResumeReady || result.BoundaryReason != "" {
		t.Fatalf("GOAWAY must not rotate source: %+v err=%v", result, err)
	}
	if got, e := os.ReadFile(result.Part.Path); e != nil || !bytes.Equal(got, append(append([]byte{}, fixture...), fixture...)) {
		t.Fatalf("source damaged after GOAWAY: %v size=%d", e, len(got))
	}
	if _, err := os.Stat(filepath.Join(workDirFor(stem), "part-0002.ts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected second part on HTTP2 GOAWAY: %v", err)
	}
}

func TestRepeated404RenewsSignedPlaylistBeforeAbandoning(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var refreshCalls atomic.Int32
	var oldSegmentReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/100.ts\n#EXTINF:2,\n/expired.ts\n")
		case "/new.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:101\n#EXTINF:2,\n/fresh.ts\n#EXT-X-ENDLIST\n")
		case "/100.ts", "/fresh.ts":
			w.Write(fixture)
		case "/expired.ts":
			oldSegmentReads.Add(1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	settings.StallTimeout = 12
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	tracker := &segmentContinuity{refreshStream: func(ctx context.Context) (StreamInfo, error) {
		refreshCalls.Add(1)
		return StreamInfo{Live: true, MediaURL: server.URL + "/new.m3u8"}, nil
	}}
	result, err := capturePart(ctx, server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/old.m3u8"}, Channel{URL: server.URL}, settings, filepath.Join(root, "renew"), 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !result.Ended || result.Segments != 2 || tracker.missing != 0 || len(result.MissingHLSDetails) != 0 {
		t.Fatalf("recoverable CDN segment was abandoned: %+v err=%v tracker=%+v", result, err, tracker)
	}
	if refreshCalls.Load() == 0 || oldSegmentReads.Load() < 3 || tracker.recovered == 0 {
		t.Fatalf("missed renewal / no proof of segment repair: refreshed=%d expiredReads=%d recovered=%d", refreshCalls.Load(), oldSegmentReads.Load(), tracker.recovered)
	}
	saved, e := os.ReadFile(result.Part.Path)
	if e != nil || len(saved) != 2*len(fixture) {
		t.Fatalf("bad recovered file: %d / %v", len(saved), e)
	}
}

func TestRescueGraceForStillAdvertisedFinalSegment(t *testing.T) {
	got, stop := segmentRescuePolicy(true, true, 600, 12)
	if stop || got < 30*time.Second {
		t.Fatalf("prematurely discarded advertised ENDLIST fragment: %v/%v", got, stop)
	}
	got, stop = segmentRescuePolicy(false, true, 600, 5)
	if !stop || got != maxSegmentRescueAge {
		t.Fatalf("unbounded retry after disappearing segment: %v/%v", got, stop)
	}
	got, stop = segmentRescuePolicy(true, false, 5, 50)
	if stop || got < time.Minute {
		t.Fatalf("still-live segment not given recovery window: %v/%v", got, stop)
	}
}
