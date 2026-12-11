package app

import (
	"bytes"
	"context"
	"encoding/binary"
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

func testADTS4626() []byte { return []byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x5f, 0xfc, 0xaa, 0xbb, 0xcc} }
func id3SyncSafe4626(size int) []byte {
	return []byte{byte((size >> 21) & 127), byte((size >> 14) & 127), byte((size >> 7) & 127), byte(size & 127)}
}
func packedAACFixture4626(t *testing.T, clock uint64, v4 bool) []byte {
	t.Helper()
	private := append([]byte(packedAACClockOwner+"\x00"), make([]byte, 8)...)
	binary.BigEndian.PutUint64(private[len(private)-8:], clock)
	frame := make([]byte, 10)
	copy(frame[:4], "PRIV")
	if v4 {
		copy(frame[4:8], id3SyncSafe4626(len(private)))
	} else {
		binary.BigEndian.PutUint32(frame[4:8], uint32(len(private)))
	}
	tag := make([]byte, 10)
	copy(tag[:3], "ID3")
	if v4 {
		tag[3] = 4
	} else {
		tag[3] = 3
	}
	copy(tag[6:10], id3SyncSafe4626(len(frame)+len(private)))
	return append(append(append(tag, frame...), private...), testADTS4626()...)
}

func TestPackedAACID3TimestampAndStrictFrames(t *testing.T) {
	for _, v4 := range []bool{false, true} {
		original := packedAACFixture4626(t, (1<<33)-123, v4)
		actual, clock, err := stripPackedAAC(original)
		if err != nil || clock == nil || *clock != (1<<33)-123 || !bytes.Equal(actual, testADTS4626()) {
			t.Fatalf("ID3v4=%t: audio=%x clock=%v err=%v", v4, actual, clock, err)
		}
		if _, c, err := stripPackedAAC(testADTS4626()); err != nil || c != nil {
			t.Fatalf("plain ADTS: %v %v", c, err)
		}
	}
	good := packedAACFixture4626(t, 1234, false)
	for name, broken := range map[string][]byte{
		"cut tag": good[:14], "cut frame": good[:len(good)-11], "no PRIV": func() []byte {
			b := bytes.Clone(good)
			i := bytes.Index(b, []byte("PRIV"))
			copy(b[i:i+4], "TXXX")
			return b
		}(),
		"invalid timestamp": func() []byte {
			b := bytes.Clone(good)
			i := bytes.Index(b, []byte(packedAACClockOwner))
			b[i+len(packedAACClockOwner)+1] = 0x80
			return b
		}(),
		"invalid syncsafe": func() []byte { b := bytes.Clone(good); b[6] = 0x80; return b }(),
		"bad ADTS":         func() []byte { b := bytes.Clone(good); b[len(b)-1] = 0; return b[:len(b)-3] }(),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := stripPackedAAC(broken); err == nil {
				t.Fatal("accepted corrupt packed audio")
			}
		})
	}
}

func TestNativePackedAACRetriesAndStripsMetadata(t *testing.T) {
	packed := packedAACFixture4626(t, 192000, false)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:1,\n/part.aac\n#EXT-X-ENDLIST\n")
		case "/part.aac":
			if attempts.Add(1) == 1 {
				w.Write(packed[:len(packed)-2])
			} else {
				w.Write(packed)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture") + ".audio"
	res, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !res.Ended || res.Segments != 1 || attempts.Load() != 2 || !strings.HasSuffix(res.Part.Path, ".aac") {
		t.Fatalf("capture=%+v err=%v tries=%d", res, err, attempts.Load())
	}
	got, e := os.ReadFile(res.Part.Path)
	if e != nil || !bytes.Equal(got, testADTS4626()) {
		t.Fatalf("stored ID3 or damaged audio: %x %v", got, e)
	}
	cp, e := loadSegmentCheckpoint(res.Part.Path)
	if e != nil || cp.LastSegmentBytes != int64(len(got)) {
		t.Fatalf("checkpoint after ID3 stripping: %+v %v", cp, e)
	}
}

func TestNativeAACCrashCheckpointResume(t *testing.T) {
	good := packedAACFixture4626(t, 90000, false)
	var oldManifest atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/first.m3u8":
			if oldManifest.Add(1) == 1 {
				fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:42\n#EXTINF:1,\n/42.aac\n")
			} else {
				http.Error(w, "expired", http.StatusForbidden)
			}
		case "/second.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:42\n#EXTINF:1,\n/42.aac\n#EXTINF:1,\n/43.aac\n#EXT-X-ENDLIST\n")
		case "/42.aac", "/43.aac":
			w.Write(good)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture") + ".audio"
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	first, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/first.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if !isHLSAuthorizationFailure(err) || !first.ResumeReady || first.Segments != 1 {
		t.Fatalf("first: %+v %v", first, err)
	}
	f, e := os.OpenFile(first.Part.Path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	f.Write([]byte("uncommitted-tail"))
	f.Close()
	second, e := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/second.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if e != nil || !second.Ended || second.Segments != 2 || second.Part.Bytes != int64(2*len(testADTS4626())) {
		t.Fatalf("resume: %+v %v", second, e)
	}
	out, e := os.ReadFile(second.Part.Path)
	if e != nil || !bytes.Equal(out, append(bytes.Clone(testADTS4626()), testADTS4626()...)) {
		t.Fatalf("resume corrupted: %x %v", out, e)
	}
}
