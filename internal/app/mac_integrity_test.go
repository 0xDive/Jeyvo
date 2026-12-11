package app

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func prepareIntegrityFixture455(t *testing.T, missing uint64) (*Manager, *Record, string) {
	t.Helper()
	root := t.TempDir()
	stem := filepath.Join(root, "capture")
	work := workDirFor(stem)
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(work, "part-0001.ts")
	if err := os.WriteFile(part, raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := newStore(filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &Record{ID: newID(), Name: "Fixture", Status: "finalizing", CaptureEndState: "incomplete", MissingSegments: missing, outputStem: stem, Files: []Part{{Path: part, Bytes: int64(len(raw)), Duration: 2}}, Bytes: int64(len(raw))}
	if err := store.addRecord(*rec); err != nil {
		t.Fatal(err)
	}
	return newManager(context.Background(), store, &http.Client{}), rec, stem
}

func TestIncompleteCaptureRetainsRecoverySourcesEvenWhenDisabled(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg missing")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe missing")
	}
	manager, rec, stem := prepareIntegrityFixture455(t, 1)
	settings := defaultSettings(filepath.Dir(stem))
	settings.KeepSourceTS = false
	settings.VideoMode = VideoCopy
	settings.OutputContainer = "mp4"
	if err := manager.finalizeRecordingContext(context.Background(), rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.RemuxErrors) > 0 {
		t.Fatalf("unexpected mux failure: %v", rec.RemuxErrors)
	}
	if rec.Verification.Status != "verified" || !strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") {
		t.Fatalf("deep proof missing: %+v", rec.Verification)
	}
	if len(rec.SourceFiles) != 1 || !strings.HasSuffix(rec.SourceFiles[0].Path, "source 01.ts") {
		t.Fatalf("recovery TS not registered: %+v", rec.SourceFiles)
	}
	if _, err := os.Stat(rec.SourceFiles[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestDecoderFailureCannotPublishCorruptMP4OrEraseSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix test shim")
	}
	realFFmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg missing")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe missing")
	}
	manager, rec, stem := prepareIntegrityFixture455(t, 0)
	shim := filepath.Join(t.TempDir(), "fakeffmpeg.sh")
	script := "#!/bin/sh\ncase \" $* \" in *' -f null '* ) echo 'broken reference frame' >&2; exit 1;; esac\nexec '" + realFFmpeg + "' \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFMPEG", shim)
	settings := defaultSettings(filepath.Dir(stem))
	settings.KeepSourceTS = false
	settings.VideoMode = VideoCopy
	settings.OutputContainer = "mp4"
	if err := manager.finalizeRecordingContext(context.Background(), rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.RemuxErrors) == 0 {
		t.Fatal("corrupt stream marked finalized")
	}
	if _, err := os.Stat(stem + ".mp4"); !os.IsNotExist(err) {
		t.Fatalf("invalid MP4 published: %v", err)
	}
	if rec.Verification.Status == "verified" {
		t.Fatal("failed decode verified")
	}
	if _, err := os.Stat(stem + ".unverified.mp4"); err != nil {
		t.Fatalf("quarantine missing: %v", err)
	}
	if len(rec.Files) != 1 {
		t.Fatalf("lost chunks: %+v", rec.Files)
	}
	if _, err := os.Stat(rec.Files[0].Path); err != nil {
		t.Fatalf("raw source lost: %v", err)
	}
}

// Even a perfectly decoded MP4 may not play with Apple's hardware decoder.
// Until QuickTime has been tested on the user's machine, never discard
// irreplaceable HLS sources automatically.
func TestCompleteCaptureAlsoRetainsRecoverySourcesUntilManualCleanup(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg missing")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe missing")
	}
	m, rec, stem := prepareIntegrityFixture455(t, 0)
	rec.CaptureEndState = "complete"
	settings := defaultSettings(filepath.Dir(stem))
	settings.KeepSourceTS = false
	settings.VideoMode = VideoCopy
	settings.OutputContainer = "mp4"
	if err := m.finalizeRecordingContext(context.Background(), rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.RemuxErrors) > 0 || rec.Verification.Status != "verified" {
		t.Fatalf("unexpected processing result: %+v", rec)
	}
	if len(rec.SourceFiles) != 1 {
		t.Fatalf("MP4 source segments were deleted without user verification: %+v", rec.SourceFiles)
	}
	if _, err := os.Stat(rec.SourceFiles[0].Path); err != nil {
		t.Fatalf("HLS source deleted: %v", err)
	}
}
