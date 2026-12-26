package ffmpeg

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReserveBlocksBeforeLaunchingEncoder(t *testing.T) {
	dir := t.TempDir()
	low := errors.New("reserve reached")
	ctx := WithResources(context.Background(), Resources{CheckSpace: func(p string) error {
		if p != dir {
			t.Fatal(p)
		}
		return low
	}})
	cmd := exec.Command("missing-ffmpeg-for-test", "-c:v", "libx264", filepath.Join(dir, "movie.mp4"))
	_, err := Run(ctx, cmd)
	if !errors.Is(err, ErrDiskReserve) || !errors.Is(err, low) || cmd.Process != nil {
		t.Fatalf("unexpected launch: %v", err)
	}
}
