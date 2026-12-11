package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeFFmpeg(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh fake FFmpeg script is POSIX-only")
	}
	dir := t.TempDir()
	executable := filepath.Join(dir, "ffmpeg")
	calls := filepath.Join(dir, "calls.log")
	contents := "#!/bin/sh\necho called >> \"$JEYVO_FFMPEG_CALLS\"\necho ' V..... h264_nvenc GPU encoder'\n"
	if err := os.WriteFile(executable, []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFMPEG", executable)
	t.Setenv("JEYVO_FFMPEG_CALLS", calls)
	return executable, calls
}

func assertProbeCount(t *testing.T, path string, expected int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && expected > 0 {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "called"); got != expected {
		t.Fatalf("FFmpeg was executed %d times, expected %d", got, expected)
	}
}

func TestHardwareCapabilitiesSurviveRestart(t *testing.T) {
	_, calls := fakeFFmpeg(t)
	dataDir := t.TempDir()
	first := newVideoCapabilitiesCache(dataDir)
	if caps := first.get(context.Background(), false); !caps.NVENCH264 || !caps.FFmpegPresent {
		t.Fatalf("initial hardware scan failed: %+v", caps)
	}
	assertProbeCount(t, calls, 1)
	if _, err := os.Stat(filepath.Join(dataDir, "hardware-cache.json")); err != nil {
		t.Fatalf("persistent hardware cache not written: %v", err)
	}
	// New Go object simulates a fresh process, with the same app data folder.
	afterRestart := newVideoCapabilitiesCache(dataDir)
	for i := 0; i < 5; i++ {
		if caps := afterRestart.get(context.Background(), false); !caps.NVENCH264 {
			t.Fatal("lost cached GPU support")
		}
	}
	assertProbeCount(t, calls, 1)
	if caps := afterRestart.get(context.Background(), true); !caps.NVENCH264 {
		t.Fatal("explicit refresh changed fake GPU support")
	}
	assertProbeCount(t, calls, 2)
	// Refreshed results remain persistent across another simulated restart.
	third := newVideoCapabilitiesCache(dataDir)
	_ = third.get(context.Background(), false)
	assertProbeCount(t, calls, 2)
}

func TestHardwareCacheInvalidatesAfterFFmpegChange(t *testing.T) {
	executable, calls := fakeFFmpeg(t)
	dir := t.TempDir()
	original := newVideoCapabilitiesCache(dir)
	_ = original.get(context.Background(), false)
	assertProbeCount(t, calls, 1)

	// Simulate an in-place FFmpeg update, including a timestamp change.
	content := "#!/bin/sh\necho called >> \"$JEYVO_FFMPEG_CALLS\"\necho ' V..... hevc_nvenc GPU encoder'\n"
	if err := os.WriteFile(executable, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	updated := time.Now().Add(15 * time.Second)
	if err := os.Chtimes(executable, updated, updated); err != nil {
		t.Fatal(err)
	}

	next := newVideoCapabilitiesCache(dir)
	caps := next.get(context.Background(), false)
	assertProbeCount(t, calls, 2)
	if !caps.NVENCHEVC || caps.NVENCH264 {
		t.Fatalf("unexpected results after FFmpeg update: %+v", caps)
	}
}

func TestHardwareCacheHandlesCorruptDiskData(t *testing.T) {
	_, calls := fakeFFmpeg(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hardware-cache.json"), []byte("not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	if !newVideoCapabilitiesCache(dir).get(context.Background(), false).NVENCH264 {
		t.Fatal("failed to recover from corrupted cache")
	}
	assertProbeCount(t, calls, 1)
}
