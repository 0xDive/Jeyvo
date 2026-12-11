package mediaverify

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFullDecodeOfH264AAC(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	file := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	if err := VerifyDeep(context.Background(), file); err != nil {
		t.Fatal(err)
	}
}
