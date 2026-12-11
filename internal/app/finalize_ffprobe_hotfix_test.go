package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func requireVideoTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("requires ffprobe")
	}
}

func TestFFmpegStreamCopyRecoveryHandlesCyrillicAndQuote(t *testing.T) {
	requireVideoTools(t)
	folder := filepath.Join(t.TempDir(), "Макс's стрим - parts")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := 1; i < 3; i++ {
		path := filepath.Join(folder, "часть 0"+string(rune('0'+i))+".ts")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	target := filepath.Join(filepath.Dir(folder), "восстановленная запись.mp4")
	size, err := remuxWithFFmpegCopy(context.Background(), paths, target, "mp4")
	if err != nil {
		t.Fatal(err)
	}
	if size < 1024 {
		t.Fatalf("empty output %d", size)
	}
	if result, err := mediaverify.Verify(context.Background(), target, 0); err != nil || result.DurationSeconds <= 0 {
		t.Fatalf("result invalid: %+v %v", result, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source deleted: %v", err)
		}
	}
	if _, err := remuxWithFFmpegCopy(context.Background(), paths, target, "mp4"); err == nil {
		t.Fatal("fallback overwrote verified MP4")
	}
}

func TestManualRepairPreservesTSWhenQuickTimeCompatibilityCannotBeProven(t *testing.T) {
	requireVideoTools(t)
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix ffprobe test shim")
	}
	folder := t.TempDir()
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	var sources []string
	for i := 0; i < 2; i++ {
		source := filepath.Join(folder, "part-000"+string(rune('1'+i))+".ts")
		if err := os.WriteFile(source, raw, 0600); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, source)
	}
	realProbe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(folder, "first-probe-completed")
	shim := filepath.Join(folder, "probe-shim.sh")
	content := "#!/bin/sh\nif [ ! -f '" + marker + "' ]; then\n  touch '" + marker + "'\n  echo 'moov atom not found' >&2\n  exit 1\nfi\nexec '" + realProbe + "' \"$@\"\n"
	if err := os.WriteFile(shim, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFPROBE", shim)
	target := filepath.Join(folder, "финал.mp4")
	_, _, err = recoverSavedTS(context.Background(), sources, target, "mp4", "copy")
	if err == nil || !strings.Contains(err.Error(), "moov atom not found") {
		t.Fatalf("unsafe output was accepted as repaired: %v", err)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("unverified MP4 published: %v", statErr)
	}
	for _, source := range sources {
		if _, statErr := os.Stat(source); statErr != nil {
			t.Fatalf("TS source lost: %v", statErr)
		}
	}

}

func TestRecoverTSCopyDoesNotReportFailedProbeAsSuccess(t *testing.T) {
	requireVideoTools(t)
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix ffprobe test shim")
	}
	folder := t.TempDir()
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(folder, "part-001.ts")
	if err := os.WriteFile(source, raw, 0600); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(folder, "always-fail.sh")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\necho 'Invalid data found when processing input' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFPROBE", shim)
	target := filepath.Join(folder, "final.mp4")
	if _, _, err := recoverSavedTS(context.Background(), []string{source}, target, "mp4", "copy"); err == nil || !strings.Contains(err.Error(), "Invalid data found") {
		t.Fatalf("must report real FFprobe error, got %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("unverified file presented as complete: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source lost: %v", err)
	}
}

func TestFinalizeRejectsFFmpegFailureWithoutNativeQuickTimeUnsafeFallback(t *testing.T) {
	requireVideoTools(t)
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix ffprobe test shim")
	}
	folder := t.TempDir()
	stem := filepath.Join(folder, "Макс - эфир")
	working := workDirFor(stem)
	if err := os.MkdirAll(working, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: newID(), Name: "Макс", Status: "finalizing", outputStem: stem}
	for i := 0; i < 2; i++ {
		src := filepath.Join(working, "part-000"+string(rune('1'+i))+".ts")
		if err := os.WriteFile(src, raw, 0600); err != nil {
			t.Fatal(err)
		}
		rec.Files = append(rec.Files, Part{Path: src, Bytes: int64(len(raw)), Duration: 1})
	}
	store, err := newStore(filepath.Join(folder, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	realProbe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(folder, "first")
	shim := filepath.Join(folder, "ffprobe.sh")
	script := "#!/bin/sh\nif [ ! -f '" + first + "' ]; then touch '" + first + "'; echo 'sample table missing' >&2; exit 1; fi\nexec '" + realProbe + "' \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFPROBE", shim)
	settings := defaultSettings(folder)
	settings.OutputContainer = "mp4"
	settings.VideoMode = VideoCopy
	ctx, cancel := context.WithCancel(context.Background())
	manager := newManager(ctx, store, nil)
	defer func() { cancel(); manager.wait() }()
	if err := manager.finalizeRecordingContext(ctx, &rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.RemuxErrors) == 0 {
		t.Fatal("failed FFprobe was silently treated as QuickTime-compatible")
	}
	if _, err := os.Stat(stem + ".mp4"); !os.IsNotExist(err) {
		t.Fatalf("an unverified MP4 was published: %v", err)
	}
	if rec.Verification.Status == "verified" {
		t.Fatal("native mux mistakenly reported a verified MP4")
	}
	if len(rec.Files) != 2 {
		t.Fatalf("recoverable source count changed: %+v", rec.Files)
	}
	for _, source := range rec.Files {
		if _, err := os.Stat(source.Path); err != nil {
			t.Fatalf("missing original TS: %v", err)
		}
	}
}
