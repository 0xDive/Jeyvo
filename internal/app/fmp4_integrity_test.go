package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestFMP4FragmentFramingRejectsCorruptedHTTP2(t *testing.T) {
	good, e := os.ReadFile("testdata/fmp4build/000.m4s")
	if e != nil {
		t.Fatal(e)
	}
	if err := validateFMP4Fragment(good); err != nil {
		t.Fatal(err)
	}
	for label, invalid := range map[string][]byte{
		"truncated":    good[:len(good)-55],
		"empty":        nil,
		"broken size":  func() []byte { x := bytes.Clone(good); x[0] = 0x7f; return x }(),
		"missing moof": []byte{0, 0, 0, 8, 'f', 'r', 'e', 'e', 0, 0, 0, 8, 'f', 'r', 'e', 'e'},
		"mdat first":   []byte{0, 0, 0, 8, 'm', 'd', 'a', 't', 0, 0, 0, 8, 'm', 'o', 'o', 'f'},
	} {
		t.Run(label, func(t *testing.T) {
			if err := validateFMP4Fragment(invalid); !errors.Is(err, errCorruptSegment) {
				t.Fatalf("accepted broken fragment: %v", err)
			}
		})
	}
}

func TestNativeCaptureRetriesTruncatedFMP4Segment(t *testing.T) {
	init, e := os.ReadFile("testdata/fmp4build/init.mp4")
	if e != nil {
		t.Fatal(e)
	}
	media, e := os.ReadFile("testdata/fmp4build/000.m4s")
	if e != nil {
		t.Fatal(e)
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:15\n#EXTINF:1,\n/fragment.m4s\n#EXT-X-ENDLIST\n")
		case "/init.mp4":
			w.Write(init)
		case "/fragment.m4s":
			if attempts.Add(1) == 1 {
				w.Write(media[:len(media)-10])
			} else {
				w.Write(media)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture")
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !result.Ended || result.Segments != 1 || attempts.Load() != 2 {
		t.Fatalf("failed retry: %+v err=%v attempts=%d", result, err, attempts.Load())
	}
	stored, e := os.ReadFile(result.Part.Path)
	if e != nil || !bytes.Equal(stored, append(bytes.Clone(init), media...)) {
		t.Fatalf("corrupt data committed, err=%v size=%d", e, len(stored))
	}
}
