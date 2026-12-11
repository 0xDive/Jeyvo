package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func mkFinalizationTestManager(t *testing.T, rec Record) (*Manager, *Store) {
	t.Helper()
	st, err := newStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	manager := newManager(ctx, st, nil)
	t.Cleanup(func() { cancel(); manager.wait() })
	return manager, st
}

func TestFallbackPartsAlreadyPublishedMP4DoesNotRelinkSelf(t *testing.T) {
	folder := t.TempDir()
	stem := filepath.Join(folder, "Макс")
	published := stem + " - parts"
	if err := os.MkdirAll(published, 0700); err != nil {
		t.Fatal(err)
	}
	var paths []Part
	for i := 1; i <= 6; i++ {
		path := filepath.Join(published, "часть 0"+string(rune('0'+i))+".mp4")
		if err := os.WriteFile(path, []byte(strings.Repeat("media", 220)), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, Part{Path: path, Bytes: 1100})
	}
	rec := Record{ID: "prepublished", Name: "Макс", OutputStem: stem, outputStem: stem, Files: paths, StartedAt: time.Now()}
	manager, st := mkFinalizationTestManager(t, rec)
	for i := 0; i < 2; i++ {
		manager.fallbackParts(&rec, Settings{}, context.DeadlineExceeded)
	}
	for i, p := range paths {
		if _, err := os.Stat(p.Path); err != nil {
			t.Fatalf("part %d lost: %v", i+1, err)
		}
		if rec.Files[i].Path != p.Path {
			t.Fatalf("part changed from published path: %#v", rec.Files)
		}
	}
	saved := st.read().Recordings[0]
	if len(saved.RemuxErrors) != 2 {
		t.Fatalf("errors not persisted: %#v", saved.RemuxErrors)
	}
}

func TestFallbackPartsReuseHardlinkWithoutErasingOriginalOnError(t *testing.T) {
	folder := t.TempDir()
	stem := filepath.Join(folder, "record")
	sources := filepath.Join(folder, "working")
	recovery := stem + " - parts"
	if err := os.MkdirAll(sources, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(recovery, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sources, "fragment.mp4")
	dst := filepath.Join(recovery, "часть 01.mp4")
	if err := os.WriteFile(path, []byte(strings.Repeat("capture", 160)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, dst); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	rec := Record{ID: "linked", Name: "Макс", OutputStem: stem, outputStem: stem, Files: []Part{{Path: path}}, StartedAt: time.Now()}
	manager, st := mkFinalizationTestManager(t, rec)
	manager.fallbackParts(&rec, Settings{}, context.DeadlineExceeded)
	if rec.Files[0].Path != dst || st.read().Recordings[0].Files[0].Path != dst {
		t.Fatalf("must reuse existing hardlink: %+v", rec.Files)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("old working link still present: %v", err)
	}
}

func TestFallbackPartsNeverReplacesUnrelatedFile(t *testing.T) {
	folder := t.TempDir()
	stem := filepath.Join(folder, "record")
	recovery := stem + " - parts"
	if err := os.MkdirAll(recovery, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(folder, "stream.mp4")
	dst := filepath.Join(recovery, "часть 01.mp4")
	if err := os.WriteFile(src, []byte("good original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("different user file"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "conflict", Name: "Макс", OutputStem: stem, outputStem: stem, Files: []Part{{Path: src}}, StartedAt: time.Now()}
	manager, _ := mkFinalizationTestManager(t, rec)
	manager.fallbackParts(&rec, Settings{}, context.DeadlineExceeded)
	if rec.Files[0].Path != src {
		t.Fatalf("source replaced: %+v", rec.Files)
	}
	if actual, err := os.ReadFile(src); err != nil || string(actual) != "good original" {
		t.Fatalf("source damaged: %s %v", actual, err)
	}
	if actual, err := os.ReadFile(dst); err != nil || string(actual) != "different user file" {
		t.Fatalf("foreign file damaged: %s %v", actual, err)
	}
}

func TestRecoverMP4NumberedDirectoryAndLosslessCopy(t *testing.T) {
	requireVideoTools(t)
	folder := filepath.Join(t.TempDir(), "Макс's стрим - parts")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		filename := filepath.Join(folder, "часть 0"+string(rune('0'+i))+".mp4")
		if err := os.WriteFile(filename, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := findRecoverableMP4(folder)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(folder), "восстановление.mp4")
	size, encoded, err := recoverSavedMP4(context.Background(), paths, target, "copy")
	if err != nil {
		t.Fatal(err)
	}
	if encoded || size < 1024 {
		t.Fatalf("unexpected result: %v %d", encoded, size)
	}
	if _, _, err := recoverSavedMP4(context.Background(), paths, target, "copy"); err == nil {
		t.Fatal("overwrote existing result")
	}
	for _, part := range paths {
		if _, err := os.Stat(part); err != nil {
			t.Fatalf("deleted original %v", err)
		}
	}
}

func TestRecoverMP4RefusesNumberGapsAndNonNumberedFiles(t *testing.T) {
	folder := t.TempDir()
	for _, part := range []string{"часть 01.mp4", "часть 03.mp4"} {
		if err := os.WriteFile(filepath.Join(folder, part), []byte(strings.Repeat("x", 1024)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := findRecoverableMP4(folder); err == nil {
		t.Fatal("accepted missing part 2")
	}
	if err := os.WriteFile(filepath.Join(folder, "other.mp4"), []byte(strings.Repeat("x", 1024)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := findRecoverableMP4(folder); err == nil {
		t.Fatal("accepted an unknown part")
	}
}

func TestDiagnosePartWithBadMP4(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe missing")
	}
	folder := t.TempDir()
	good := filepath.Join(folder, "часть 01.mp4")
	bad := filepath.Join(folder, "часть 02.mp4")
	raw, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte(strings.Repeat("X", 1024)), 0600); err != nil {
		t.Fatal(err)
	}
	diagnosis := diagnoseCaptureParts(context.Background(), []string{good, bad})
	if !strings.Contains(diagnosis, "часть 01.mp4: video h264") || !strings.Contains(diagnosis, "часть 02.mp4: FFprobe") {
		t.Fatalf("insufficient diagnostics: %q", diagnosis)
	}
}

func TestCopyMuxReportsReasonWhenFFmpegExitsSilently(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shim only")
	}
	folder := t.TempDir()
	script := filepath.Join(folder, "ffmpeg-silent.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFMPEG", script)
	raw, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(folder, "a.mp4"), filepath.Join(folder, "b.mp4")
	if err := os.WriteFile(a, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, raw, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = remuxWithFFmpegCopy(context.Background(), []string{a, b}, filepath.Join(folder, "result.mp4"), "mp4")
	if err == nil || !strings.Contains(err.Error(), "без диагностического текста") && !strings.Contains(err.Error(), "FFmpeg не предоставил текст ошибки") {
		t.Fatalf("silent error not explained: %v", err)
	}
}
