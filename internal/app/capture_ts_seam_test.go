package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func seamlessFixtures4624(t *testing.T) ([]byte, []byte) {
	t.Helper()
	prev, err := os.ReadFile("testdata/continuous_455_00.ts")
	if err != nil {
		t.Fatal(err)
	}
	next, err := os.ReadFile("testdata/continuous_455_01.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range [][]byte{prev, next} {
		if err := validateTransportSegment(s); err != nil {
			t.Fatal(err)
		}
	}
	return prev, next
}

func TestTSSeamClassifier(t *testing.T) {
	prev, next := seamlessFixtures4624(t)
	if !seamlessTSTransition(prev, next) {
		t.Fatal("continuous MPEG-TS timeline falsely rejected")
	}
	if seamlessTSTransition(prev, prev) {
		t.Fatal("reset clock / repeated packets falsely joined")
	}
	badCC := bytes.Clone(next)
	badCC[3] ^= 3 // PAT continuity counter; valid internally, invalid at seam
	if seamlessTSTransition(prev, badCC) {
		t.Fatal("transport counter discontinuity falsely joined")
	}
	badPSI := bytes.Clone(next)
	for i := 0; i+188 <= len(badPSI); i += 188 {
		if (uint16(badPSI[i+1]&31)<<8 | uint16(badPSI[i+2])) == 4096 {
			// Same packet CC and PCR, different PMT stream topology must split.
			at := i + 5 + int(badPSI[i+4])
			if at+16 < i+188 {
				badPSI[at+13] ^= 1
			}
			break
		}
	}
	if seamlessTSTransition(prev, badPSI) {
		t.Fatal("changed PMT falsely joined")
	}
}

func TestDiscontinuityTagWithSeamlessTSKeepsOneCapture(t *testing.T) {
	a, b := seamlessFixtures4624(t)
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.m3u8":
			n := polls.Add(1)
			body := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/a.ts\n"
			if n > 1 {
				body += "#EXT-X-DISCONTINUITY\n#EXTINF:2,\n/b.ts\n#EXT-X-ENDLIST\n"
			}
			fmt.Fprint(w, body)
		case "/a.ts":
			w.Write(a)
		case "/b.ts":
			w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	stem := filepath.Join(t.TempDir(), "capture")
	result, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/media.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !result.Ended || result.Segments != 2 || result.SeamlessDiscontinuities != 1 || result.BoundaryReason != "" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	actual, err := os.ReadFile(result.Part.Path)
	if err != nil || !bytes.Equal(actual, append(bytes.Clone(a), b...)) {
		t.Fatalf("TS contents modified or split, err=%v len=%d", err, len(actual))
	}
}

func TestRealClockResetReclocked(t *testing.T) {
	a, _ := seamlessFixtures4624(t)
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.m3u8":
			n := polls.Add(1)
			body := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/a.ts\n"
			if n > 1 {
				body += "#EXT-X-DISCONTINUITY\n#EXTINF:2,\n/b.ts\n#EXT-X-ENDLIST\n"
			}
			fmt.Fprint(w, body)
		case "/a.ts", "/b.ts":
			w.Write(a)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture")
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/media.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !result.Ended || result.BoundaryReason != "" || result.Segments != 2 || result.ReclockedDiscontinuities != 1 {
		t.Fatalf("compatible clock reset not repaired: err=%v result=%+v", err, result)
	}
	file, readErr := os.ReadFile(result.Part.Path)
	if readErr != nil || len(file) != len(a)*2 || !bytes.Equal(file[:len(a)], a) || bytes.Equal(file[len(a):], a) || !seamlessTSTransition(file[:len(a)], file[len(a):]) {
		t.Fatalf("bad reclocked MPEG-TS contents: err=%v bytes=%d", readErr, len(file))
	}
}
