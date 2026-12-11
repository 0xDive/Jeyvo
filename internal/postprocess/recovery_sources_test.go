package postprocess

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func writeArchivePart(t *testing.T, folder, name string) string {
	t.Helper()
	path := filepath.Join(folder, name)
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 1200)), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArchiveSourceDiscoveryOrderAndHistoricalNames(t *testing.T) {
	for _, format := range []string{".ts", ".mp4"} {
		t.Run(format, func(t *testing.T) {
			folder := t.TempDir()
			expected := []string{
				writeArchivePart(t, folder, "часть 1"+format),
				writeArchivePart(t, folder, "part_02"+format),
				writeArchivePart(t, folder, "source 003"+format),
			}
			if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := FindArchivedParts(folder)
			if err != nil || !reflect.DeepEqual(got, expected) {
				t.Fatalf("archive order: %v, %v", got, err)
			}
			got, err = FindNumberedParts(folder, format)
			if err != nil || !reflect.DeepEqual(got, expected) {
				t.Fatalf("explicit format: %v, %v", got, err)
			}
		})
	}
}

func TestArchiveDiscoveryRejectsAmbiguousOrUnsafeInputs(t *testing.T) {
	cases := map[string][]string{
		"number gap":       {"часть 01.ts", "часть 03.ts"},
		"duplicate number": {"часть 01.ts", "part-1.ts"},
		"unknown filename": {"part-0001.ts", "other.ts"},
		"mixed formats":    {"часть 01.ts", "часть 01.mp4"},
		"zero index":       {"part-0.ts"},
		"overflow":         {"part-18446744073709551616.ts"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			folder := t.TempDir()
			for _, file := range files {
				writeArchivePart(t, folder, file)
			}
			if parts, err := FindArchivedParts(folder); err == nil {
				t.Fatalf("unsafe archive accepted: %+v", parts)
			}
		})
	}
	t.Run("short mp4", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "part-1.mp4"), []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
		if parts, err := FindArchivedParts(dir); err == nil {
			t.Fatalf("incomplete mp4 accepted: %v", parts)
		}
	})
	t.Run("empty ts", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "part-1.ts"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if parts, err := FindArchivedParts(dir); err == nil {
			t.Fatalf("empty ts accepted: %v", parts)
		}
	})
	t.Run("symlinked source", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink privileges on Windows")
		}
		folder := t.TempDir()
		original := writeArchivePart(t, t.TempDir(), "original.ts")
		if err := os.Symlink(original, filepath.Join(folder, "part-1.ts")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if parts, err := FindArchivedParts(folder); err == nil {
			t.Fatalf("symlink accepted: %v", parts)
		}
	})
	t.Run("symlinked directory", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink privileges on Windows")
		}
		dir := t.TempDir()
		writeArchivePart(t, dir, "part-1.ts")
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if parts, err := FindArchivedParts(alias); err == nil {
			t.Fatalf("symlink directory accepted: %v", parts)
		}
	})
}

func TestExplicitScannerDoesNotAdoptOtherFormat(t *testing.T) {
	dir := t.TempDir()
	ts := writeArchivePart(t, dir, "часть 01.ts")
	_ = writeArchivePart(t, dir, "часть 01.mp4")
	got, err := FindNumberedParts(dir, ".ts")
	if err != nil || !reflect.DeepEqual(got, []string{ts}) {
		t.Fatalf("CLI TS discovery changed: %v, %v", got, err)
	}
	if got, err := FindArchivedParts(dir); err == nil {
		t.Fatalf("automatic recovery accepted mixed source: %v", got)
	}
}
