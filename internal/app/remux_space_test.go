package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFFmpegFallbackHonorsFreeSpaceReserve(t *testing.T) {
	folder := t.TempDir()
	first := filepath.Join(folder, "part01.ts")
	second := filepath.Join(folder, "part02.ts")
	for _, file := range []string{first, second} {
		if err := os.WriteFile(file, make([]byte, 188*10), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(folder, "recording.mp4")
	if err := ensureRemuxFreeSpace([]string{first, second}, target, 0); err != nil {
		t.Fatalf("a small remux should fit with no reserve: %v", err)
	}
	if err := ensureRemuxFreeSpace([]string{first, second}, target, 1024); err == nil || !strings.Contains(err.Error(), "недостаточно") {
		t.Fatalf("missing free-space guard for a 1024 GiB reserve: %v", err)
	}
	if err := ensureRemuxFreeSpace([]string{first, filepath.Join(folder, "missing.ts")}, target, 0); err == nil {
		t.Fatal("missing original source was silently accepted")
	}
}
