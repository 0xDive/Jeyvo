package app

import (
	"bytes"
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

// A CDN may renew the EXT-X-MAP URL every hour without changing the init
// bytes. Such a renewal must not turn one healthy eight-hour capture into
// eight independent MP4 files, irrespective of the output size.
func TestFMP4InitURIRenewalKeepsOneFile(t *testing.T) {
	dir := "testdata/fmp4build"
	init, err := os.ReadFile(filepath.Join(dir, "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playlist.m3u8" {
			n := hits.Add(1)
			manifest := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-MAP:URI=\"/init.mp4?token=older\"\n"
			for i := 0; i < 2; i++ {
				manifest += fmt.Sprintf("#EXTINF:1.0,\n/%03d.m4s\n", i)
			}
			if n >= 2 {
				manifest += "#EXT-X-MAP:URI=\"/init.mp4?token=renewed\"\n"
				for i := 2; i < 4; i++ {
					manifest += fmt.Sprintf("#EXTINF:1.0,\n/%03d.m4s\n", i)
				}
				manifest += "#EXT-X-ENDLIST\n"
			}
			_, _ = w.Write([]byte(manifest))
			return
		}
		if r.URL.Path == "/init.mp4" {
			_, _ = w.Write(init)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, strings.TrimPrefix(r.URL.Path, "/")))
	}))
	defer server.Close()
	stem := filepath.Join(t.TempDir(), "stream")
	res, err := capturePart(context.Background(), server.Client(), StreamInfo{MediaURL: server.URL + "/playlist.m3u8"}, Channel{URL: server.URL}, Settings{StallTimeout: 30}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !res.Ended || res.Segments != 4 || res.InitRenewals != 1 || res.BoundaryReason != "" {
		t.Fatalf("err=%v, res=%+v", err, res)
	}
	expected := append([]byte(nil), init...)
	for i := 0; i < 4; i++ {
		data, e := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%03d.m4s", i)))
		if e != nil {
			t.Fatal(e)
		}
		expected = append(expected, data...)
	}
	actual, e := os.ReadFile(res.Part.Path)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(expected, actual) {
		t.Fatalf("fMP4 differed from original media; saved=%d wanted=%d", len(actual), len(expected))
	}
}

func TestFMP4InitContentsChangedSplitSafely(t *testing.T) {
	dir := "testdata/fmp4build"
	init, err := os.ReadFile(filepath.Join(dir, "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playlist.m3u8" {
			n := hits.Add(1)
			body := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-MAP:URI=\"/init.mp4?generation=1\"\n#EXTINF:1.0,\n/000.m4s\n"
			if n >= 2 {
				body += "#EXT-X-MAP:URI=\"/init.mp4?generation=2\"\n#EXTINF:1.0,\n/001.m4s\n#EXT-X-ENDLIST\n"
			}
			_, _ = w.Write([]byte(body))
			return
		}
		if r.URL.Path == "/init.mp4" {
			copyInit := append([]byte(nil), init...)
			if r.URL.Query().Get("generation") == "2" {
				copyInit[len(copyInit)-1] ^= 0x1
			}
			_, _ = w.Write(copyInit)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, strings.TrimPrefix(r.URL.Path, "/")))
	}))
	defer server.Close()
	stem := filepath.Join(t.TempDir(), "stream")
	seen := map[uint64]bool{}
	info := StreamInfo{MediaURL: server.URL + "/playlist.m3u8"}
	ch := Channel{URL: server.URL}
	first, err := capturePart(context.Background(), server.Client(), info, ch, Settings{StallTimeout: 30}, stem, 1, seen, nil, nil)
	if err != errDiscontinuity || first.BoundaryReason != "fmp4_init_changed" || first.Part.BoundaryReason != "fmp4_init_changed" || first.Segments != 1 {
		t.Fatalf("first: %v %+v", err, first)
	}
	second, err := capturePart(context.Background(), server.Client(), info, ch, Settings{StallTimeout: 30}, stem, 2, seen, nil, nil)
	if err != nil || !second.Ended || second.Segments != 1 || first.Part.Path == second.Part.Path {
		t.Fatalf("second: %v %+v", err, second)
	}
}

func TestFMP4RedundantDiscontinuityDoesNotSplit(t *testing.T) {
	dir := "testdata/fmp4build"
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playlist.m3u8" {
			n := hits.Add(1)
			body := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXTINF:1.0,\n/000.m4s\n"
			if n >= 2 {
				body += "#EXT-X-DISCONTINUITY\n#EXTINF:1.0,\n/001.m4s\n#EXT-X-ENDLIST\n"
			}
			_, _ = w.Write([]byte(body))
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, strings.TrimPrefix(r.URL.Path, "/")))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	res, err := capturePart(ctx, server.Client(), StreamInfo{MediaURL: server.URL + "/playlist.m3u8"}, Channel{URL: server.URL}, Settings{StallTimeout: 30}, filepath.Join(t.TempDir(), "record"), 1, map[uint64]bool{}, nil, nil)
	// This fixture's 000.m4s and 001.m4s have continuous tfdt on
	// both tracks. The manifest marker alone is not a real media reset.
	if err != nil || !res.Ended || res.BoundaryReason != "" || res.Segments != 2 || res.FMP4SeamlessDiscontinuities != 1 {
		t.Fatalf("redundant discontinuity should remain one part: %v %+v", err, res)
	}
}

func TestHLSMapByteRangeChangeDetected(t *testing.T) {
	a := MapInfo{URI: "https://example.test/init", Range: &ByteRange{Length: 20, Offset: 0}}
	b := MapInfo{URI: "https://example.test/init", Range: &ByteRange{Length: 20, Offset: 20}}
	if sameHLSMap(a, b) {
		t.Fatal("changed byte range silently ignored")
	}
	cp := copyHLSMap(&a)
	cp.Range.Offset = 40
	if a.Range.Offset != 0 {
		t.Fatal("map copied by reference")
	}
	if !sameHLSMap(a, a) {
		t.Fatal("identical maps differ")
	}
}

func TestTransientManifestFailureDoesNotRotatePart(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			_, _ = w.Write(fixture)
			return
		}
		i := requests.Add(1)
		if i >= 2 && i <= 4 {
			http.Error(w, "cdn temporary problem", http.StatusServiceUnavailable)
			return
		}
		body := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:7\n#EXTINF:1,\n/000.ts\n"
		if i >= 5 {
			body += "#EXTINF:1,\n/001.ts\n#EXT-X-ENDLIST\n"
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	res, err := capturePart(context.Background(), server.Client(), StreamInfo{MediaURL: server.URL + "/playlist.m3u8"}, Channel{URL: server.URL}, Settings{StallTimeout: 20}, filepath.Join(t.TempDir(), "saved"), 1, map[uint64]bool{}, nil, nil)
	if err != nil || !res.Ended || res.Segments != 2 || res.Part.Bytes != int64(2*len(fixture)) {
		t.Fatalf("err=%v result=%+v requests=%d", err, res, requests.Load())
	}
	if requests.Load() < 5 {
		t.Fatalf("manifest failures not simulated")
	}
}
