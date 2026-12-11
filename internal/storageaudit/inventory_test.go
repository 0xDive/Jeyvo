package storageaudit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestScanSeparatesManagedRecoverableAndUnknownFiles(t *testing.T) {
	root := t.TempDir()
	managed := filepath.Join(root, "complete.mp4")
	missing := filepath.Join(root, "missing.mp4")
	active := filepath.Join(root, "live.ts")
	source := filepath.Join(root, "source.ts")
	writeFixture(t, managed, "completed")
	if err := os.Link(managed, source); err != nil {
		t.Skipf("filesystem does not support hard links: %v", err)
	}
	writeFixture(t, filepath.Join(root, "unknown.ts"), "outside of history")
	writeFixture(t, filepath.Join(root, ".jeyvo", "capture", "part-1.ts.part"), "keep me")
	writeFixture(t, filepath.Join(root, ".jeyvo-concat-12345.txt"), "transient list")
	writeFixture(t, filepath.Join(root, ".jeyvo-trash", "deleted.ts"), "in trash")
	writeFixture(t, filepath.Join(root, "failed-output.mp4"), "failed")

	input := ScanInput{
		Root: root, ReserveBytes: 1024,
		Verification: VerificationCounts{Verified: 1},
		Expected: map[string]ExpectedFile{
			managed: {RecordID: "finished", Bytes: 9, Primary: true},
			missing: {RecordID: "finished", Bytes: 123, Primary: true},
			active:  {RecordID: "live", Bytes: 100, Primary: true},
			source:  {RecordID: "finished", Primary: false},
		},
		ActiveRecords:       map[string]bool{"live": true},
		SourceAliases:       map[string]bool{source: true},
		IsRejectedOutput:    func(path string) bool { return filepath.Base(path) == "failed-output.mp4" },
		CheckRejectedOutput: func(root, relative string) (int, bool) { return 2, false },
	}
	inv, err := Scan(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if inv.MissingCount != 1 || inv.MismatchCount != 0 || inv.VerificationVerified != 1 || inv.ReserveBytes != 1024 {
		t.Fatalf("wrong ownership summary: %+v", inv)
	}
	if inv.ManagedBytes != 9 || inv.TrashBytes == 0 || inv.UntrackedBytes == 0 || inv.RecoverableBytes == 0 || inv.ScratchBytes == 0 {
		t.Fatalf("wrong sizes (hard link counted twice?): %+v", inv)
	}
	if inv.TotalBytes != inv.ManagedBytes+inv.TrashBytes+inv.DeletingBytes+inv.UntrackedBytes+inv.RecoverableBytes+inv.ScratchBytes+inv.OtherBytes {
		t.Fatalf("category sizes do not sum to total: %+v", inv)
	}
	seen := map[string]bool{}
	for _, f := range inv.Findings {
		seen[f.Kind] = true
		if f.Kind == "failed_output" && f.CanDiscard {
			t.Fatal("cannot discard output with unverified source fragments")
		}
	}
	for _, kind := range []string{"missing", "recoverable", "untracked", "failed_output", "scratch"} {
		if !seen[kind] {
			t.Errorf("expected %s finding, got %+v", kind, inv.Findings)
		}
	}
	if _, err := os.Stat(managed); err != nil {
		t.Fatalf("read-only scan modified media: %v", err)
	}
}

func TestScanMissingRootAndCancelledContext(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-yet-created")
	inv, err := Scan(context.Background(), ScanInput{Root: root})
	if err != nil || inv.FilesScanned != 0 || inv.MissingCount != 0 || len(inv.Warnings) != 1 {
		t.Fatalf("new installation must be empty, not corrupt: %+v %v", inv, err)
	}
	root = t.TempDir()
	writeFixture(t, filepath.Join(root, "still-here.ts"), "preserve")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inv, err = Scan(ctx, ScanInput{Root: root})
	if err != nil || !inv.Partial {
		t.Fatalf("cancelled scan should report incomplete result: %+v %v", inv, err)
	}
}

func TestScanRejectsSymlinkRootAndSkipsSymlinkedFiles(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "external.ts")
	writeFixture(t, external, "no-touch")
	link := filepath.Join(root, "link.ts")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inv, err := Scan(context.Background(), ScanInput{Root: root})
	if err != nil || len(inv.Findings) != 1 || inv.Findings[0].Kind != "unsafe" || inv.TotalBytes != 0 {
		t.Fatalf("unsafe symlink should be reported but not followed: %+v %v", inv, err)
	}
	rootLink := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(context.Background(), ScanInput{Root: rootLink}); err == nil {
		t.Fatal("root symlink must not be followed")
	}
}

func TestScratchCleanupOnlyRemovesOriginalExpiredLists(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := filepath.Join(root, ".jeyvo-concat-123.txt")
	fresh := filepath.Join(root, ".jeyvo-concat-456.txt")
	video := filepath.Join(root, "source.ts.part")
	writeFixture(t, old, "old")
	writeFixture(t, fresh, "fresh")
	writeFixture(t, video, "video")
	aged := now.Add(-14 * 24 * time.Hour)
	if err := os.Chtimes(old, aged, aged); err != nil {
		t.Fatal(err)
	}
	found, err := FindOldScratch(context.Background(), root, 7, now)
	if err != nil || len(found) != 1 || found[0].Path != old {
		t.Fatalf("only the expired FFmpeg text list is eligible: %+v %v", found, err)
	}
	// A file replaced after preview cannot be deleted with an old token.
	writeFixture(t, old, "modified")
	if err := RemoveScratchCandidate(root, found[0], 7, now); err == nil {
		t.Fatal("modified list deleted")
	}
	if err := os.Chtimes(old, aged, aged); err != nil {
		t.Fatal(err)
	}
	found, err = FindOldScratch(context.Background(), root, 7, now)
	if err != nil || len(found) != 1 {
		t.Fatal(err)
	}
	if err := RemoveScratchCandidate(root, found[0], 7, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expired list remains: %v", err)
	}
	for _, path := range []string{fresh, video} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unrelated file removed: %s: %v", path, err)
		}
	}
}

func TestScratchRejectsSymlinkedParent(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	old := filepath.Join(outside, ".jeyvo-concat-111.txt")
	writeFixture(t, old, "source")
	aged := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(old, aged, aged); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "shortcut")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	candidate := ScratchCandidate{Path: filepath.Join(root, "shortcut", filepath.Base(old)), Size: 6, Modified: aged}
	if err := RemoveScratchCandidate(root, candidate, 7, time.Now()); err == nil {
		t.Fatal("followed symlink and deleted external media")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("external file altered: %v", err)
	}
}
