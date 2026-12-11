package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMergeOldIndividualMP4Parts(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg required only for old standalone MP4 migration")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe not available")
	}
	folder := t.TempDir()
	fixture, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for i := 1; i <= 7; i++ {
		part := filepath.Join(folder, "part-"+string(rune('0'+i))+".mp4")
		if err := os.WriteFile(part, fixture, 0600); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part)
	}
	target := filepath.Join(folder, "completed.mp4")
	size, err := mergeLegacyMP4(context.Background(), parts, target)
	if err != nil || size < 7*int64(len(fixture))/2 {
		t.Fatalf("merge legacy MP4 failed: %v (size %d)", err, size)
	}
	if _, err = mergeLegacyMP4(context.Background(), parts, target); err == nil {
		t.Fatal("accepted overwrite")
	}
	if _, err = os.Stat(parts[0]); err != nil {
		t.Fatal("old MP4 source deleted", err)
	}
	b, err := exec.Command("ffmpeg", "-v", "error", "-i", target, "-f", "null", "-").CombinedOutput()
	if err != nil || len(b) > 0 {
		t.Fatalf("merged old MP4 is invalid: %v, %s", err, b)
	}
}
