package mediaverify

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyCompatibilityRequiresSources(t *testing.T) {
	if err := CheckCopyCompatibility(context.Background(), "", nil); err == nil || !strings.Contains(err.Error(), "нет частей") {
		t.Fatalf("empty list unexpectedly accepted: %v", err)
	}
}

func TestVerifyAssembledDurationDetectsMissingPart(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("requires FFprobe")
	}
	// Use a versioned fixture already checked into the repository. Two
	// copies represent two independently readable chunks.
	original := filepath.Join("..", "media", "testdata", "fmp4_avc_aac.mp4")
	if _, err := os.Stat(original); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	if _, ok := readMediaPartDuration(context.Background(), mustFindProbe(t), original); !ok {
		t.Skip("fixture duration not available in this FFprobe")
	}
	probe := mustFindProbe(t)
	duration, _ := readMediaPartDuration(context.Background(), probe, original)
	if err := VerifyAssembledDuration(context.Background(), []string{original, original}, duration*2); err != nil {
		t.Fatalf("complete duration rejected: %v", err)
	}
	if err := VerifyAssembledDuration(context.Background(), []string{original, original}, duration); err == nil || !strings.Contains(err.Error(), "объединение неполное") {
		t.Fatalf("dropped part accepted: %v", err)
	}
}

func mustFindProbe(t *testing.T) string {
	t.Helper()
	probe, err := findCompanionFFprobe()
	if err != nil {
		t.Skipf("FFprobe not available: %v", err)
	}
	return probe
}
