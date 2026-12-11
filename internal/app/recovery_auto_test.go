package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

// Verify the public repair entry-point, not only the preflight helper. The
// previous auto guard incorrectly rejected auto before trying copy.
func TestAutoRecoversMatchingMP4PartsWithoutEncoding(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe unavailable")
	}
	dir := t.TempDir()
	first := filepath.Join(dir, "part-0001.mp4")
	second := filepath.Join(dir, "part-0002.mp4")
	out, err := exec.Command(ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "2",
		"-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-t", "2",
		"-c:v", "libx264", "-threads:v", "2", "-pix_fmt", "yuv420p", "-y", first).CombinedOutput()
	if err != nil {
		t.Skipf("libx264 fixture unavailable: %v, %s", err, out)
	}
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, data, 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "combined.mp4")
	size, encoded, err := recoverSavedMP4(context.Background(), []string{first, second}, target, "auto")
	if err != nil {
		t.Fatalf("auto failed to recover compatible MP4 parts: %v", err)
	}
	if encoded || size < 1024 {
		t.Fatalf("auto should use copy without re-encoding; got encoded=%v size=%v", encoded, size)
	}
	result, err := mediaverify.Verify(context.Background(), target, 4.0)
	if err != nil || result.DurationSeconds < 3.6 {
		t.Fatalf("combined media is shortened: %v / %v", result, err)
	}
	for _, path := range []string{first, second} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source was removed: %v", err)
		}
	}
}

func TestCopyRejectsDifferentMP4ParameterSetsBeforeNativeJoin(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe unavailable")
	}
	dir := t.TempDir()
	files := make([]string, 0, 2)
	for _, profile := range []string{"main", "high"} {
		source := filepath.Join(dir, profile+".mp4")
		out, err := exec.Command(ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "2",
			"-f", "lavfi", "-i", "testsrc2=size=176x100:rate=25", "-t", "1.2",
			"-c:v", "libx264", "-threads:v", "2", "-profile:v", profile, "-pix_fmt", "yuv420p", "-y", source).CombinedOutput()
		if err != nil {
			t.Skipf("libx264 fixture unavailable: %v, %s", err, out)
		}
		files = append(files, source)
	}
	target := filepath.Join(dir, "combined.mp4")
	_, _, err = recoverSavedMP4(context.Background(), files, target, "copy")
	if err == nil || !strings.Contains(err.Error(), "SPS/PPS") {
		t.Fatalf("unsafe MP4 copy not rejected correctly: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("unsafe output was published: %v", err)
	}
}
