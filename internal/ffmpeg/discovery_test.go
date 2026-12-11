package ffmpeg

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fake test-only binary"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExplicitBinariesAndAdjacentProbe(t *testing.T) {
	dir := t.TempDir()
	f := makeExecutable(t, dir, "ffmpeg")
	probe := makeExecutable(t, dir, "ffprobe")
	t.Setenv("JEYVO_FFMPEG", f)
	t.Setenv("JEYVO_FFPROBE", "")
	got, err := Find()
	if err != nil || got != f {
		t.Fatalf("find ffmpeg: %q %v", got, err)
	}
	got, err = FindProbe()
	if err != nil || got != probe {
		t.Fatalf("find ffprobe: %q %v", got, err)
	}
	t.Setenv("JEYVO_FFPROBE", filepath.Join(dir, "missing"))
	if _, err := FindProbeFor(f); err == nil || !strings.Contains(err.Error(), "JEYVO_FFPROBE") {
		t.Fatalf("explicit invalid override should not fall back: %v", err)
	}
}

func TestInvalidFFmpegOverrideDoesNotFallBackToSystem(t *testing.T) {
	t.Setenv("JEYVO_FFMPEG", filepath.Join(t.TempDir(), "no-ffmpeg"))
	if _, err := Find(); err == nil || !strings.Contains(err.Error(), "JEYVO_FFMPEG") {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestOverrideMustBeExecutableFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JEYVO_FFMPEG", dir)
	if _, err := Find(); err == nil {
		t.Fatal("directory cannot be executed")
	}
	if runtime.GOOS != "windows" {
		p := filepath.Join(dir, "ffmpeg")
		if err := os.WriteFile(p, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("JEYVO_FFMPEG", p)
		if _, err := Find(); err == nil {
			t.Fatal("non-executable file accepted")
		}
	}
}
