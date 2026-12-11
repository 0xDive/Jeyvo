package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVideoCapabilitiesCachedUntilForced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ffmpeg fixture; Windows console is checked by cross-compiling")
	}
	dir := t.TempDir()
	output := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "ffmpeg")
	scriptContents := "#!/bin/sh\nprintf 'called\\n' >> \"$JEYVO_FFMPEG_CALLS\"\nprintf ' V..... h264_nvenc NVIDIA encoder\\n'\n"
	if err := os.WriteFile(script, []byte(scriptContents), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFMPEG", script)
	t.Setenv("JEYVO_FFMPEG_CALLS", output)
	api := &API{hardware: newVideoCapabilitiesCache(t.TempDir())}
	for i := 0; i < 4; i++ {
		caps := api.videoCapabilities(false)
		if !caps.FFmpegPresent || !caps.NVENCH264 {
			t.Fatalf("unexpected probe result: %+v", caps)
		}
	}
	calls, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(calls), "called"); n != 1 {
		t.Fatalf("want 1 cached invocation, got %d", n)
	}
	_ = api.videoCapabilities(true)
	calls, err = os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(calls), "called"); n != 2 {
		t.Fatalf("want a new invocation on refresh, got %d", n)
	}
}
