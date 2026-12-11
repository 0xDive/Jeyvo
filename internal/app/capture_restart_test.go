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
	"time"
)

func fixtureCheckpoint4626(t *testing.T, stem string, ext string, media []byte, init []byte, seq uint64) string {
	t.Helper()
	path := filepath.Join(workDirFor(stem), fmt.Sprintf("part-%04d%s.part", 1, ext))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	all := append(bytes.Clone(init), media...)
	if err := os.WriteFile(path, all, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Path: path, Bytes: int64(len(all)), Duration: 2}, 1, seq, 0, media); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPairedAVRestartRequiresBothVerifiedSegments(t *testing.T) {
	video := nativeFixture4622(t)
	audio := testADTS4626()
	var damaged atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:200\n#EXTINF:2,\n/200.ts\n")
		case "/a.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:900\n#EXTINF:2,\n/900.aac\n")
		case "/200.ts":
			w.Write(video)
		case "/900.aac":
			if damaged.Load() {
				w.Write(packedAACFixture4626(t, 90000, false)[:len(packedAACFixture4626(t, 90000, false))-1])
				return
			}
			w.Write(packedAACFixture4626(t, 90000, false))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "record")
	pathVideo := fixtureCheckpoint4626(t, stem, ".ts", video, nil, 200)
	pathAudio := fixtureCheckpoint4626(t, stem+".audio", ".aac", audio, nil, 900)
	rec := Record{OutputStem: stem, Status: "recording", SourceHasSeparateAudio: true, Files: []Part{{Path: pathVideo, Bytes: int64(len(video))}}}
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/v.m3u8", AudioURL: srv.URL + "/a.m3u8"}
	ch := Channel{URL: srv.URL}
	cp, err := verifyRestartCapture(context.Background(), srv.Client(), info, ch, rec)
	if err != nil || cp.Sequence != 200 {
		t.Fatalf("pair not verified: %+v %v", cp, err)
	}
	// The audio evidence is independent of the matching video sequence.
	damaged.Store(true)
	if _, err = verifyRestartCapture(context.Background(), srv.Client(), info, ch, rec); err == nil {
		t.Fatal("unverified audio accepted")
	}
	damaged.Store(false)
	if err := os.Remove(pathAudio); err != nil {
		t.Fatal(err)
	}
	if _, err = verifyRestartCapture(context.Background(), srv.Client(), info, ch, rec); err == nil {
		t.Fatal("pair without audio accepted")
	}
}

func TestPairedAVResumesIndependentSequenceCursors(t *testing.T) {
	video := nativeFixture4622(t)
	packed := packedAACFixture4626(t, 987654, false)
	audio := testADTS4626()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:200\n#EXTINF:2,\n/200.ts\n#EXTINF:2,\n/201.ts\n#EXT-X-ENDLIST\n")
		case "/a.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:900\n#EXTINF:2,\n/900.aac\n#EXTINF:2,\n/901.aac\n#EXT-X-ENDLIST\n")
		case "/200.ts", "/201.ts":
			w.Write(video)
		case "/900.aac", "/901.aac":
			w.Write(packed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "record")
	fixtureCheckpoint4626(t, stem, ".ts", video, nil, 200)
	fixtureCheckpoint4626(t, stem+".audio", ".aac", audio, nil, 900)
	v, e := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/v.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if e != nil || !v.Ended || v.Segments != 2 || v.Part.Bytes != int64(2*len(video)) {
		t.Fatalf("video: %+v %v", v, e)
	}
	a, e := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/a.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem+".audio", 1, map[uint64]bool{}, nil, nil)
	if e != nil || !a.Ended || a.Segments != 2 || a.Part.Bytes != int64(2*len(audio)) {
		t.Fatalf("audio: %+v %v", a, e)
	}
	vData, _ := os.ReadFile(v.Part.Path)
	aData, _ := os.ReadFile(a.Part.Path)
	if !bytes.Equal(vData, append(bytes.Clone(video), video...)) || !bytes.Equal(aData, append(bytes.Clone(audio), audio...)) {
		t.Fatal("after restart, bytes duplicated, skipped or corrupted")
	}
}

func TestNativeFMP4CrashResumeChecksMapAndTail(t *testing.T) {
	init, e := os.ReadFile("testdata/fmp4build/init.mp4")
	if e != nil {
		t.Fatal(e)
	}
	media, e := os.ReadFile("testdata/fmp4build/000.m4s")
	if e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"/new-init.mp4\"\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:1,\n/100.m4s\n#EXTINF:1,\n/101.m4s\n#EXT-X-ENDLIST\n")
		case "/new-init.mp4":
			w.Write(init)
		case "/100.m4s", "/101.m4s":
			w.Write(media)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture")
	path := fixtureCheckpoint4626(t, stem, ".mp4", media, init, 100)
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	f.Write([]byte("untrusted"))
	f.Close()
	res, e := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/v.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if e != nil || !res.Ended || res.Segments != 2 || res.Part.Bytes != int64(len(init)+2*len(media)) {
		t.Fatalf("fMP4 resume failed: %+v %v", res, e)
	}
	got, e := os.ReadFile(res.Part.Path)
	expected := append(append(bytes.Clone(init), media...), media...)
	if e != nil || !bytes.Equal(got, expected) {
		t.Fatalf("fMP4 bytes changed %d/%d %v", len(got), len(expected), e)
	}
}

func TestResumeAACAndFMP4RejectTamperingBeforeTruncation(t *testing.T) {
	init, _ := os.ReadFile("testdata/fmp4build/init.mp4")
	media, _ := os.ReadFile("testdata/fmp4build/000.m4s")
	for _, kind := range []string{".aac", ".mp4"} {
		t.Run(kind, func(t *testing.T) {
			stem := filepath.Join(t.TempDir(), "test")
			testInit, testMedia := init, media
			if kind == ".aac" {
				stem += ".audio"
				testInit = nil
				testMedia = testADTS4626()
			}
			path := fixtureCheckpoint4626(t, stem, kind, testMedia, testInit, 7)
			before, _ := os.ReadFile(path)
			before[len(before)-1] ^= 0x10
			before = append(before, []byte("pending-tail")...)
			os.WriteFile(path, before, 0600)
			f, _, _, err := resumeCaptureCheckpoint(stem, 1)
			if f != nil {
				f.Close()
			}
			if err == nil {
				t.Fatal("corrupted checkpoint accepted")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("unverified bytes modified")
			}
		})
	}
}

func TestSeparatedCaptureTransportPauseRetainsBothCheckpoints(t *testing.T) {
	video := nativeFixture4622(t)
	audio := packedAACFixture4626(t, 100000, false)
	var audioHits, videoManifest atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.m3u8":
			if videoManifest.Add(1) > 1 && audioHits.Load() > 0 {
				http.Error(w, "expired", http.StatusForbidden)
				return
			}
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:50\n#EXTINF:1,\n/50.ts\n")
		case "/audio.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:400\n#EXTINF:1,\n/400.aac\n")
		case "/50.ts":
			w.Write(video)
		case "/400.aac":
			audioHits.Add(1)
			w.Write(audio)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "record")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/video.m3u8", AudioURL: srv.URL + "/audio.m3u8", SeparateAudio: true}
	res, err := capturePart(ctx, srv.Client(), info, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if !isHLSAuthorizationFailure(err) || !res.ResumeReady || audioHits.Load() == 0 || res.Segments != 1 {
		t.Fatalf("pair split after network issue: %+v %v audio=%d", res, err, audioHits.Load())
	}
	audioPath, e := findPendingCapture(stem+".audio", 1)
	if e != nil || audioPath == "" {
		t.Fatalf("audio not kept resumable %s %v", audioPath, e)
	}
	if _, e = loadSegmentCheckpoint(audioPath); e != nil {
		t.Fatalf("audio checkpoint lost: %v", e)
	}
	videoPath, e := findPendingCapture(stem, 1)
	if e != nil || videoPath == "" {
		t.Fatalf("video not kept resumable %s %v", videoPath, e)
	}
}

func TestFMP4RestartRejectsDifferentInitialization(t *testing.T) {
	init, _ := os.ReadFile("testdata/fmp4build/init.mp4")
	media, _ := os.ReadFile("testdata/fmp4build/000.m4s")
	changed := bytes.Clone(init)
	changed[len(changed)-1] ^= 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXT-X-MEDIA-SEQUENCE:3\n#EXTINF:1,\n/3.m4s\n#EXTINF:1,\n/4.m4s\n#EXT-X-ENDLIST\n")
		case "/init.mp4":
			w.Write(changed)
		case "/3.m4s", "/4.m4s":
			w.Write(media)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture")
	fixtureCheckpoint4626(t, stem, ".mp4", media, init, 3)
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if !errors.Is(err, errDiscontinuity) || result.Part.Bytes != int64(len(init)+len(media)) || result.Segments != 1 {
		t.Fatalf("unsafe fMP4 init accepted: %+v %v", result, err)
	}
	bytesOnDisk, e := os.ReadFile(result.Part.Path)
	if e != nil || !bytes.Equal(bytesOnDisk, append(bytes.Clone(init), media...)) {
		t.Fatalf("incompatible fMP4 appended: %v", e)
	}
}

func TestChangedAudioContainerTriggersSafeBoundary(t *testing.T) {
	seg := Segment{}
	ctx := context.Background()
	client := http.DefaultClient
	if _, err := decodeCaptureSegment(ctx, client, seg, "", nativeFixture4622(t), ".aac"); !errors.Is(err, errDiscontinuity) {
		t.Fatalf("accepted TS appended to AAC: %v", err)
	}
	if _, err := decodeCaptureSegment(ctx, client, seg, "", testADTS4626(), ".ts"); !errors.Is(err, errDiscontinuity) {
		t.Fatalf("accepted AAC appended to TS: %v", err)
	}
}
