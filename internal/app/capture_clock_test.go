package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPackedAACFirstClockSurvivesLaterFragments(t *testing.T) {
	one, two := packedAACFixture4626(t, 90000, false), packedAACFixture4626(t, 180000, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:15\n#EXTINF:1,\n/15.aac\n#EXTINF:1,\n/16.aac\n#EXT-X-ENDLIST\n")
		case "/15.aac":
			w.Write(one)
		case "/16.aac":
			w.Write(two)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "capture") + ".audio"
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !result.Ended || result.Segments != 2 {
		t.Fatalf("capture: %+v %v", result, err)
	}
	cp, err := loadSegmentCheckpoint(result.Part.Path)
	if err != nil || cp.PackedAudioFirstClock == nil || cp.PackedAudioLastClock == nil || *cp.PackedAudioFirstClock != 90000 || *cp.PackedAudioLastClock != 180000 {
		t.Fatalf("clock anchor lost across segments: %+v %v", cp, err)
	}
	data, err := os.ReadFile(result.Part.Path)
	if err != nil || !bytes.Equal(data, append(bytes.Clone(testADTS4626()), testADTS4626()...)) {
		t.Fatalf("altered original AAC bytes: %x %v", data, err)
	}
	cp.PackedAudioLastClock = new(uint64)
	*cp.PackedAudioLastClock = tsClockModulo
	corrupted, _ := json.Marshal(cp)
	if err := os.WriteFile(checkpointFile(result.Part.Path), corrupted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSegmentCheckpoint(result.Part.Path); err == nil {
		t.Fatal("invalid ID3 timestamp metadata accepted")
	}
}

func TestFMP4SeamTracksAreExact(t *testing.T) {
	a, err := os.ReadFile("testdata/fmp4build/000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/fmp4build/001.m4s")
	if err != nil {
		t.Fatal(err)
	}
	if !sameFMP4ClockSeam(a, b) {
		t.Fatal("valid video/audio CMAF timeline was split")
	}
	if sameFMP4ClockSeam(a, a) {
		t.Fatal("replayed fMP4 media accepted as continuous")
	}
	reset := bytes.Clone(b)
	// The test file has tfdt version 1 in both trafs. Force one track
	// backwards while leaving box framing and media payload valid.
	i := bytes.Index(reset, []byte("tfdt"))
	if i < 0 || i+16 > len(reset) {
		t.Fatal("missing fixture tfdt")
	}
	binary.BigEndian.PutUint64(reset[i+8:i+16], 0)
	if sameFMP4ClockSeam(a, reset) {
		t.Fatal("one track reset did not split recording")
	}
	if _, err := inspectFMP4Clocks([]byte{0, 0, 0, 16, 'm', 'o', 'o', 'f'}); err == nil {
		t.Fatal("short box accepted")
	}
}

func TestNativeFMP4RedundantManifestDiscontinuityKeepsOnePart(t *testing.T) {
	init, _ := os.ReadFile("testdata/fmp4build/init.mp4")
	a, _ := os.ReadFile("testdata/fmp4build/000.m4s")
	b, _ := os.ReadFile("testdata/fmp4build/001.m4s")
	for _, tc := range []struct {
		name   string
		second []byte
		joined bool
	}{
		{"continuous", b, true}, {"clock_reset", a, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/live.m3u8":
					fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:1,\n/100.m4s\n#EXT-X-DISCONTINUITY\n#EXTINF:1,\n/101.m4s\n#EXT-X-ENDLIST\n")
				case "/init.mp4":
					w.Write(init)
				case "/100.m4s":
					w.Write(a)
				case "/101.m4s":
					w.Write(tc.second)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			stem := filepath.Join(t.TempDir(), "capture")
			result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
			if tc.joined {
				if err != nil || !result.Ended || result.Segments != 2 || result.FMP4SeamlessDiscontinuities != 1 {
					t.Fatalf("valid seam: %+v %v", result, err)
				}
				data, e := os.ReadFile(result.Part.Path)
				if e != nil || !bytes.Equal(data, append(append(bytes.Clone(init), a...), b...)) {
					t.Fatalf("unexpected fMP4 bytes: %v len=%d", e, len(data))
				}
			} else if err != errDiscontinuity || result.Segments != 1 || result.BoundaryReason != "hls_discontinuity" {
				t.Fatalf("invalid seam joined: %+v %v", result, err)
			}
		})
	}
}

func TestAudioVideoClockPlanWrapAndUnrelatedEpoch(t *testing.T) {
	for _, tc := range []struct {
		video, audio uint64
		track        string
		ticks        uint64
	}{
		{tsClockModulo - 4500, 4500, "audio", 9000},
		{4500, tsClockModulo - 4500, "video", 9000},
		{100000, 100000, "audio", 0},
	} {
		got := planAVSyncClocks(tc.video, tc.audio)
		if !got.Verified || got.DelayTrack != tc.track || got.DelayTicks != tc.ticks {
			t.Fatalf("wrong 33-bit timestamp alignment: %+v", got)
		}
	}
	if planAVSyncClocks(0, 35*90000).Verified || planAVSyncClocks(tsClockModulo, 0).Verified {
		t.Fatal("unrelated or invalid clock epochs must never produce an audio offset")
	}
}

func TestAVSyncUsesPackedClockInCopyOnlyMux(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg missing")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe missing")
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "video.ts")
	audio := filepath.Join(dir, "audio.aac")
	fixture := "testdata/avc_aac.ts"
	for _, x := range []struct{ path, mapSpec, format string }{{video, "0:v:0", "mpegts"}, {audio, "0:a:0", "adts"}} {
		cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", fixture, "-map", x.mapSpec, "-c", "copy", "-f", x.format, x.path)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Skipf("asset unsupported: %v %s", e, b)
		}
	}
	vpts, err := firstVideoPTS90k(video)
	if err != nil {
		t.Fatal(err)
	}
	adts, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	delay := uint64(18000) // packed AAC starts 200 ms after the first video PTS
	clock := (vpts + delay) % tsClockModulo
	if err := saveSegmentCheckpointWithAudioClock(audio, Part{Path: audio, Bytes: int64(len(adts)), Duration: 2}, 1, 200, 0, nil, &clock, adts); err != nil {
		t.Fatal(err)
	}
	plan := planCaptureAVSync(video, audio)
	if !plan.Verified || plan.DelayTrack != "audio" || plan.DelayTicks != delay {
		t.Fatalf("wrong alignment: %+v (videoPTS=%d)", plan, vpts)
	}
	target := filepath.Join(dir, "mux.mp4")
	var applied captureAVSync
	if _, err := muxSeparateTracks(context.Background(), video, audio, target, &applied); err != nil {
		t.Fatal(err)
	}
	if applied != plan {
		t.Fatalf("different mux clock plan: %+v %+v", applied, plan)
	}
	raw, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,start_time", "-of", "json", target).Output()
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			StartTime string `json:"start_time"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatal(err)
	}
	starts := map[string]string{}
	for _, s := range probe.Streams {
		starts[s.CodecType] = s.StartTime
	}
	if starts["audio"] == "" || starts["video"] == "" {
		t.Fatalf("lost audio/video: %s", raw)
	}
	videoStart, e := strconv.ParseFloat(starts["video"], 64)
	if e != nil {
		t.Fatal(e)
	}
	audioStart, e := strconv.ParseFloat(starts["audio"], 64)
	if e != nil {
		t.Fatal(e)
	}
	if math.Abs((audioStart-videoStart)-0.2) > 0.035 {
		t.Fatalf("packed AAC time offset was not preserved by copy-mux: video=%f audio=%f", videoStart, audioStart)
	}
}

// Simulate two independent runs with no in-memory cursor. A resumed packed
// AAC file must keep its ORIGINAL clock, not adopt the first post-restart tag.
func TestNativePackedAACClockRestart(t *testing.T) {
	first := packedAACFixture4626(t, 420000, false)
	next := packedAACFixture4626(t, 510000, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/two.m3u8":
			w.Write([]byte("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:70\n#EXTINF:1,\n/70.aac\n#EXTINF:1,\n/71.aac\n#EXT-X-ENDLIST\n"))
		case "/70.aac":
			w.Write(first)
		case "/71.aac":
			w.Write(next)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "resume") + ".audio"
	// Deliberately make the old source return a completed first manifest
	// followed by 403 without relying on in-memory state across invocations.
	// A dedicated one-shot server generates a short live manifest followed by 403.
	var manifestCalls int
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/one.m3u8" {
			manifestCalls++
			if manifestCalls == 1 {
				w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:70\n#EXTINF:1,\n" + srv.URL + "/70.aac\n"))
			} else {
				http.Error(w, "expired", http.StatusForbidden)
			}
		} else {
			http.NotFound(w, r)
		}
	}))
	defer original.Close()
	one, e := capturePart(context.Background(), original.Client(), StreamInfo{Live: true, MediaURL: original.URL + "/one.m3u8"}, Channel{URL: original.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if !isHLSAuthorizationFailure(e) || !one.ResumeReady || one.Segments != 1 {
		t.Fatalf("first capture: %+v %v", one, e)
	}
	two, e := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/two.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if e != nil || !two.Ended || two.Segments != 2 {
		t.Fatalf("resume: %+v %v", two, e)
	}
	cp, e := loadSegmentCheckpoint(two.Part.Path)
	if e != nil || cp.PackedAudioFirstClock == nil || *cp.PackedAudioFirstClock != 420000 || cp.PackedAudioLastClock == nil || *cp.PackedAudioLastClock != 510000 {
		t.Fatalf("clock reset during restart: %+v %v", cp, e)
	}
}

// A bounded synthetic sustained capture catches unexpected file rotation and
// duplicate HLS sequences; it is not represented as a real multi-hour test.
func TestNativeManySegmentsSingleTS(t *testing.T) {
	const count = 180
	media := nativeFixture4622(t)
	var tries int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live.m3u8" {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:2000\n")
			for i := 0; i < count; i++ {
				fmt.Fprintf(w, "#EXTINF:1,\n/seg/%d.ts\n", 2000+i)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		} else if strings.HasPrefix(r.URL.Path, "/seg/") {
			tries++
			w.Write(media)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "many")
	result, e := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, map[uint64]bool{}, nil, nil)
	if e != nil || !result.Ended || result.Segments != count || result.Part.Bytes != int64(count*len(media)) || tries != count {
		t.Fatalf("missing/duplicated segments: %+v %v, requests=%d", result, e, tries)
	}
	paths, e := filepath.Glob(filepath.Join(workDirFor(stem), "part-*"))
	if e != nil || len(paths) != 1 || paths[0] != result.Part.Path {
		t.Fatalf("unexpected auto rotation: %v %v", paths, e)
	}
	checkpoint, e := loadSegmentCheckpoint(result.Part.Path)
	if e != nil || checkpoint.Segments != count || checkpoint.Sequence != 2000+count-1 || checkpoint.Bytes != result.Part.Bytes {
		t.Fatalf("wrong durable cursor: %+v %v", checkpoint, e)
	}
}

func TestRestartRejectsChangedID3ClockWithSameADTS(t *testing.T) {
	media := testADTS4626()
	clock := uint64(90000)
	stem := filepath.Join(t.TempDir(), "track") + ".audio"
	path := filepath.Join(workDirFor(stem), "part-0001.aac.part")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpointWithAudioClock(path, Part{Path: path, Bytes: int64(len(media)), Duration: 1}, 1, 50, 0, nil, &clock, media); err != nil {
		t.Fatal(err)
	}
	var changeClock atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playlist.m3u8" {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:50\n#EXTINF:1,\n/50.aac\n")
			return
		}
		if r.URL.Path == "/50.aac" {
			current := clock
			if changeClock.Load() {
				current += 9000
			}
			w.Write(packedAACFixture4626(t, current, false))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if _, err := verifyRestartRendition(context.Background(), srv.Client(), srv.URL+"/playlist.m3u8", srv.URL, path); err != nil {
		t.Fatalf("matching clock rejected: %v", err)
	}
	changeClock.Store(true)
	if _, err := verifyRestartRendition(context.Background(), srv.Client(), srv.URL+"/playlist.m3u8", srv.URL, path); err == nil {
		t.Fatal("same ADTS payload with changed ID3 clock accepted")
	}
}
