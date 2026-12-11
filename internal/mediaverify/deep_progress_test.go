package mediaverify

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFullDecodeReportsProgress(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	path := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	var count int
	var last float64
	if err := VerifyDeepWithProgress(context.Background(), path, func(seconds float64) {
		if seconds < last {
			t.Errorf("progress reversed %.3f<%.3f", seconds, last)
		}
		last = seconds
		count++
	}); err != nil {
		t.Fatal(err)
	}
	if count == 0 || last <= 0 {
		t.Fatalf("no FFmpeg timestamps returned: count=%d last=%f", count, last)
	}
}
