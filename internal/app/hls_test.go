package app

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseHLSAndQuality(t *testing.T) {
	master := `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=3600000,RESOLUTION=1920x1080,FRAME-RATE=60,CODECS="hvc1.1.6.L120,mp4a.40.2"
hevc.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1280x720,FRAME-RATE=60,CODECS="avc1.4D401F,mp4a.40.2"
avc.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360,CODECS="avc1.42E01E,mp4a.40.2"
low.m3u8
`
	p, err := parsePlaylist([]byte(master), "https://example.org/a/master.m3u8")
	if err != nil || len(p.Variants) != 3 {
		t.Fatalf("parse: %+v, %v", p, err)
	}
	v, err := chooseVariant(p.Variants, "best")
	if err != nil || v.Height != 720 {
		t.Fatalf("should choose AVC: %+v, %v", v, err)
	}
	v, err = chooseVariant(p.Variants, "360p,best")
	if err != nil || v.Height != 360 {
		t.Fatalf("should choose 360p: %+v, %v", v, err)
	}
	v, err = chooseVariant(p.Variants, "1080p60,720p60,best")
	if err != nil || v.Height != 720 {
		t.Fatalf("fallback to AVC: %+v, %v", v, err)
	}
}

func TestManifestSequenceAndMap(t *testing.T) {
	body := `#EXTM3U
#EXT-X-TARGETDURATION:2
#EXT-X-MEDIA-SEQUENCE:88
#EXT-X-MAP:URI="init.mp4",BYTERANGE="24@0"
#EXTINF:2.0,
#EXT-X-BYTERANGE:100@500
video.m4s
#EXT-X-DISCONTINUITY
#EXTINF:2.0,
#EXT-X-BYTERANGE:100
video.m4s
#EXT-X-ENDLIST
`
	p, err := parsePlaylist([]byte(body), "https://a.example/x/live.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if p.MediaSequence != 88 || p.TargetDuration != 2*time.Second || len(p.Segments) != 2 || !p.EndList {
		t.Fatalf("bad playlist: %+v", p)
	}
	if p.Segments[0].Sequence != 88 || p.Segments[1].Sequence != 89 || !p.Segments[1].Discontinuity {
		t.Fatalf("sequence/discontinuity %+v", p.Segments)
	}
	if p.Segments[1].Range.Offset != 600 {
		t.Fatalf("byterange offset: %+v", p.Segments[1].Range)
	}
	if p.Segments[0].Map == nil || p.Segments[0].Map.URI != "https://a.example/x/init.mp4" {
		t.Fatal("missing init")
	}
}

func TestEncryptedHLSAES(t *testing.T) {
	key := []byte("1234567890123456")
	ts, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	pad := 16 - len(ts)%16
	raw := append(append([]byte{}, ts...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	iv := make([]byte, 16)
	binary.BigEndian.PutUint64(iv[8:], 5)
	block, _ := aes.NewCipher(key)
	enc := make([]byte, len(raw))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc, raw)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/key" {
			_, _ = w.Write(key)
		}
	}))
	defer srv.Close()
	seg := Segment{Sequence: 5, Key: KeyInfo{Method: "AES-128", URI: srv.URL + "/key"}}
	decoded, err := decryptSegment(context.Background(), srv.Client(), seg, "", enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, ts) {
		t.Fatal("decrypted bytes differ")
	}
	seg.Key.Method = "SAMPLE-AES"
	if _, err = decryptSegment(context.Background(), srv.Client(), seg, "", enc); err == nil {
		t.Fatal("DRM should be rejected")
	}
}

func TestCaptureLiveEndToEnd(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel.m3u8" {
			step++
			manifest := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:22\n#EXTINF:2.0,\n/s1.ts\n"
			if step >= 2 {
				manifest += "#EXTINF:2.0,\n/s2.ts\n"
			}
			if step >= 3 {
				manifest += "#EXT-X-ENDLIST\n"
			}
			fmt.Fprint(w, manifest)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".ts") {
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(fixture)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	ch := Channel{ID: "1", Name: "Тест", URL: srv.URL + "/channel.m3u8", Quality: "best", Enabled: true}
	info, err := probe(context.Background(), srv.Client(), ch)
	if err != nil || !info.Live {
		t.Fatalf("probe: %+v %v", info, err)
	}
	settings := defaultSettings(t.TempDir())
	settings.RecordingsDir = t.TempDir()
	settings.StallTimeout = 15
	stem, err := makeRecordStem(settings, ch, info, time.Now(), newID())
	if err != nil {
		t.Fatal(err)
	}
	gotUpdates := 0
	res, err := capturePart(context.Background(), srv.Client(), info, ch, settings, stem, 1, map[uint64]bool{}, func(part Part) {
		if part.Bytes > 0 {
			gotUpdates++
		}
	}, nil)
	if err != nil || !res.Ended {
		t.Fatalf("capture error: %v, %+v", err, res)
	}
	if res.Part.Bytes != int64(2*len(fixture)) || res.Part.Duration != 4 || res.Segments != 2 {
		t.Fatalf("bad result: %+v", res)
	}
	if !strings.HasSuffix(res.Part.Path, ".ts") {
		t.Fatalf("wrong container %s", res.Part.Path)
	}
	saved, err := os.ReadFile(res.Part.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, append(append([]byte{}, fixture...), fixture...)) {
		t.Fatal("data changed during capture")
	}
	if gotUpdates < 2 {
		t.Fatal("progress not called")
	}
}

func TestStoreAndFilename(t *testing.T) {
	dir := t.TempDir()
	s, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ch := Channel{ID: newID(), Name: "Название: слэш / точка.", URL: "https://some.org/live.m3u8", Quality: "best", Enabled: true}
	if err = s.addChannel(ch); err != nil {
		t.Fatal(err)
	}
	if err = s.addChannel(ch); err == nil {
		t.Fatal("duplicate accepted")
	}
	r := Record{ID: newID(), ChannelID: ch.ID, Name: ch.Name, Status: "recording", StartedAt: time.Now(), Files: []Part{}}
	if err = s.addRecord(r); err != nil {
		t.Fatal(err)
	}
	s2, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := s2.read()
	if len(d.Channels) != 1 || len(d.Recordings) != 1 || d.Recordings[0].Status != "interrupted" {
		t.Fatalf("restart: %+v", d)
	}
	if strings.ContainsAny(safeName(ch.Name, 70), `/\\:*?"<>|`) {
		t.Fatal("unsafe filename")
	}
	settings := d.Settings
	settings.RecordingsDir = t.TempDir()
	stem, err := makeRecordStem(settings, ch, StreamInfo{Title: "Видео: #1/что?", Author: "Streamer"}, time.Now(), newID())
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(stem) != "" {
		t.Log("extension-like title okay")
	}
	if _, err = os.Stat(filepath.Dir(stem)); err != nil {
		t.Fatal(err)
	}
	stats, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && stats.Mode().Perm()&0077 != 0 {
		t.Fatalf("private configuration has public permissions: %o", stats.Mode().Perm())
	}
}

func TestFMP4NativeFragments(t *testing.T) {
	dir := "testdata/fmp4build"
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/media.m3u8"}
	ch := Channel{ID: "1", Name: "fMP4", URL: info.MediaURL, Quality: "best", Enabled: true}
	settings := defaultSettings(t.TempDir())
	settings.RecordingsDir = t.TempDir()
	settings.StallTimeout = 15
	stem, err := makeRecordStem(settings, ch, info, time.Now(), newID())
	if err != nil {
		t.Fatal(err)
	}
	res, err := capturePart(context.Background(), srv.Client(), info, ch, settings, stem, 1, map[uint64]bool{}, func(Part) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ended || !strings.HasSuffix(res.Part.Path, ".mp4") || res.Part.Bytes < 30000 {
		t.Fatalf("bad fMP4 %+v", res)
	}
	init, _ := os.ReadFile(filepath.Join(dir, "init.mp4"))
	saved, _ := os.ReadFile(res.Part.Path)
	if !bytes.HasPrefix(saved, init) {
		t.Fatal("fMP4 init segment missing")
	}
}

func TestSeparatedAudioExplicitlyRejected(t *testing.T) {
	master := `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="main",DEFAULT=YES,URI="audio.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720,CODECS="avc1.4D401F,mp4a.40.2",AUDIO="audio"
video.m3u8
`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, master) }))
	defer s.Close()
	_, _, _, err := resolveMedia(context.Background(), s.Client(), s.URL, "best", s.URL)
	if err == nil || !strings.Contains(err.Error(), "раздельные") {
		t.Fatalf("must reject to prevent silent video: %v", err)
	}
}

func TestHLSPDTNotInferredAcrossDiscontinuity(t *testing.T) {
	body := `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:10
#EXT-X-PROGRAM-DATE-TIME:2026-10-20T13:00:00Z
#EXTINF:2,
a.ts
#EXT-X-DISCONTINUITY
#EXTINF:2,
b.ts
#EXT-X-PROGRAM-DATE-TIME:2026-10-20T13:00:12Z
#EXTINF:2,
c.ts
#EXT-X-ENDLIST
`
	p, err := parsePlaylist([]byte(body), "https://example.test/stream.m3u8")
	if err != nil || len(p.Segments) != 3 {
		t.Fatalf("parse HLS: %+v %v", p, err)
	}
	if p.Segments[0].ProgramDate.IsZero() || !p.Segments[1].ProgramDate.IsZero() || p.Segments[2].ProgramDate.IsZero() {
		t.Fatalf("imaginary PDT across discontinuity: %+v", p.Segments)
	}
}
