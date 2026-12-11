package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeFailedArtifactFixture(t *testing.T, root string) (relative string, original []string, suspect string) {
	t.Helper()
	stem := filepath.Join(root, "Макс", "2026-10-16", "Макс - !альбом !тг")
	folder := stem + " - parts"
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		p := filepath.Join(folder, "часть 0"+string(rune('0'+i))+".mp4")
		if err := os.WriteFile(p, []byte(strings.Repeat("segment", 400)), 0600); err != nil {
			t.Fatal(err)
		}
		original = append(original, p)
	}
	suspect = stem + ".unverified-3.mp4"
	if err := os.WriteFile(suspect, []byte(strings.Repeat("bad-media", 700)), 0600); err != nil {
		t.Fatal(err)
	}
	relative, _ = filepath.Rel(root, suspect)
	return
}

func TestStorageFindsAndManuallyDiscardsOnlyRejectedCopies(t *testing.T) {
	_, manager, srv, root := deleteFixture(t)
	relative, originals, bad := makeFailedArtifactFixture(t, root)
	inv, err := manager.scanStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range inv.Findings {
		if item.Path == relative {
			if item.Kind != "failed_output" || !item.CanDiscard {
				t.Fatalf("expected actionable failed output: %#v", item)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("missing failed output in scan: %#v", inv.Findings)
	}
	code, resp := requestLibrary44(t, srv.URL, "POST", "/api/storage/unverified/preview", `{"path":"`+filepath.ToSlash(relative)+`"}`)
	// Windows expects its native separator in the relative path.
	if runtime.GOOS == "windows" {
		code, resp = requestLibrary44(t, srv.URL, "POST", "/api/storage/unverified/preview", `{"path":"`+strings.ReplaceAll(filepath.ToSlash(relative), "/", "\\\\")+`"}`)
	}
	if code != 200 {
		t.Fatalf("preview %d %#v", code, resp)
	}
	if resp["source_count"].(float64) != 3 {
		t.Fatalf("no sources %#v", resp)
	}
	token := resp["token"].(string)
	code, resp = requestLibrary44(t, srv.URL, "POST", "/api/storage/unverified/discard", `{"token":"`+token+`"}`)
	if code != 200 {
		t.Fatalf("discard %d %#v", code, resp)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("rejected file was not removed: %v", err)
	}
	for _, p := range originals {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("source lost: %v", err)
		}
	}
	code, _ = requestLibrary44(t, srv.URL, "POST", "/api/storage/unverified/discard", `{"token":"`+token+`"}`)
	if code != 409 {
		t.Fatalf("one-time authorization replayed: %d", code)
	}
}

func TestStorageRejectsMissingSourcesAndChangedArtifacts(t *testing.T) {
	_, manager, _, root := deleteFixture(t)
	rel, sources, bad := makeFailedArtifactFixture(t, root)
	plan, err := manager.previewUnverifiedDiscard(rel)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.discardUnverified(plan.Token); err == nil {
		t.Fatal("changed file deleted")
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sources[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.previewUnverifiedDiscard(rel); err == nil {
		t.Fatal("incomplete capture parts allowed deletion")
	}
	if _, err := manager.previewUnverifiedDiscard("../outside.unverified.mp4"); err == nil {
		t.Fatal("path escape allowed")
	}
	if _, err := manager.previewUnverifiedDiscard(strings.TrimSuffix(rel, "-3.mp4") + ".mp4"); err == nil {
		t.Fatal("nonexistent item allowed")
	}
	// Unknown untracked media must remain untouched.
	other := filepath.Join(root, "other.mp4")
	if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.previewUnverifiedDiscard("other.mp4"); err == nil {
		t.Fatal("normal video eligible for deletion")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateRejectedMuxNeverKeepsSecondCopy(t *testing.T) {
	folder := t.TempDir()
	src := filepath.Join(folder, "part-0001.ts")
	if err := os.WriteFile(src, []byte(strings.Repeat("x", 4096)), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(folder, "Кириллица.mp4")
	if err := os.WriteFile(target, []byte(strings.Repeat("bad", 2000)), 0600); err != nil {
		t.Fatal(err)
	}
	first, again, err := quarantineUnverifiedOnce(target, []string{src})
	if err != nil || again {
		t.Fatal(first, again, err)
	}
	if err := os.WriteFile(target, []byte(strings.Repeat("bad", 2000)), 0600); err != nil {
		t.Fatal(err)
	}
	second, again, err := quarantineUnverifiedOnce(target, []string{src})
	if err != nil || !again || second != first {
		t.Fatal(second, again, err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("duplicate output still exists")
	}
	if _, err := os.Lstat(first); err != nil {
		t.Fatal("first diagnostic artifact missing")
	}
	if _, err := os.Lstat(src); err != nil {
		t.Fatal("source deleted")
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("last"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := quarantineUnverifiedOnce(target, []string{src}); err == nil {
		t.Fatal("removed only rejected output when sources unavailable")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("new output must be preserved when sources missing")
	}
}

func TestFFmpegFailClosedDoesNotPublishUnverifiedOrDashTwo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("FFprobe shell shim unavailable")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	folder := t.TempDir()
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	sources := []string{}
	for i := 1; i < 3; i++ {
		p := filepath.Join(folder, "part-000"+string(rune('0'+i))+".ts")
		if err := os.WriteFile(p, raw, 0600); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, p)
	}
	probe := filepath.Join(folder, "broken-ffprobe.sh")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\necho 'test rejection' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFPROBE", probe)
	target := filepath.Join(folder, "target.mp4")
	if _, _, err := recoverSavedTS(context.Background(), sources, target, "mp4", "copy"); err == nil {
		t.Fatal("invalid MP4 accepted")
	}
	if _, err := os.Lstat(filepath.Join(folder, "target.unverified.mp4")); !os.IsNotExist(err) {
		t.Fatalf("FFprobe rejected input before MP4 assembly; no unverified output should be published: %v", err)
	}
	if _, _, err := recoverSavedTS(context.Background(), sources, target, "mp4", "copy"); err == nil {
		t.Fatal("second invalid MP4 accepted")
	}
	if _, err := os.Lstat(filepath.Join(folder, "target.unverified-2.mp4")); !os.IsNotExist(err) {
		t.Fatal("second multi-GB artifact created")
	}
	for _, p := range sources {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("source lost", err)
		}
	}
}

func TestDiscardedFirstArtifactDoesNotCauseNewDuplicates(t *testing.T) {
	folder := t.TempDir()
	target := filepath.Join(folder, "Макс - весь стрим.mp4")
	earlier := filepath.Join(folder, "Макс - весь стрим.unverified-3.mp4")
	if err := os.WriteFile(earlier, []byte("prior rejected"), 0600); err != nil {
		t.Fatal(err)
	}
	found, err := firstRejectedOutput(target)
	if err != nil || found != earlier {
		t.Fatalf("older artifact not found: %s %v", found, err)
	}
}

func TestUnverifiedDiscardRefusesMixedOriginalArchive(t *testing.T) {
	_, manager, _, root := deleteFixture(t)
	rel, originals, suspect := makeFailedArtifactFixture(t, root)
	folder := filepath.Dir(originals[0])
	mixed := filepath.Join(folder, "part-0001.ts")
	if err := os.WriteFile(mixed, []byte(strings.Repeat("x", 188)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.previewUnverifiedDiscard(rel); err == nil {
		t.Fatal("unverified MP4 was eligible for deletion with a mixed original archive")
	}
	if _, err := os.Stat(suspect); err != nil {
		t.Fatalf("rejected MP4 deleted: %v", err)
	}
	for _, original := range originals {
		if _, err := os.Stat(original); err != nil {
			t.Fatalf("source removed: %v", err)
		}
	}
}
