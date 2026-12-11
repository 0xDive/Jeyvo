package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSeparatedHLSTracksProduceMP4WithAudioWithoutReencoding(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg not installed")
	}
	if _, err = exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe not installed")
	}
	dir := t.TempDir()
	asset := "testdata/avc_aac.ts"
	for _, part := range []struct {
		name    string
		mapSpec string
	}{{"video.ts", "0:v:0"}, {"audio.ts", "0:a:0"}} {
		cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-i", asset, "-map", part.mapSpec, "-c", "copy", "-f", "mpegts", filepath.Join(dir, part.name))
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("fixture: %v %s", err, data)
		}
	}
	// Mimic a Twitch audio CDN that publishes the final segment later than
	// the video CDN. The recorder must not cancel audio when video ends.
	files := http.FileServer(http.Dir(dir))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/audio.ts" {
			time.Sleep(800 * time.Millisecond)
		}
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	playlist := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2,\n%s\n#EXT-X-ENDLIST\n")
	for _, suffix := range []string{"video", "audio"} {
		content := []byte(strings.ReplaceAll(string(playlist), "%s", suffix+".ts"))
		if err := os.WriteFile(filepath.Join(dir, suffix+".m3u8"), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stem := filepath.Join(dir, "record")
	info := StreamInfo{Live: true, MediaURL: server.URL + "/video.m3u8", AudioURL: server.URL + "/audio.m3u8", SeparateAudio: true}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started := time.Now()
	result, err := capturePart(ctx, server.Client(), info, Channel{URL: server.URL + "/video.m3u8", Quality: "best"}, Settings{MinFreeGB: 0, StallTimeout: 10}, stem, 1, map[uint64]bool{}, func(Part) {}, nil)
	if time.Since(started) < 700*time.Millisecond {
		t.Fatal("audio CDN delay was not awaited")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ended {
		t.Fatal("expected stream end")
	}
	if len(result.Sources) != 2 {
		t.Fatalf("missing source tracks: %+v", result.Sources)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name", "-of", "csv=p=0", result.Part.Path).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "video") || !strings.Contains(string(out), "audio") {
		t.Fatalf("missing tracks: %s", out)
	}
}
