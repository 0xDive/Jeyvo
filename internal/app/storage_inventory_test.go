package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func storageTestWrite(t *testing.T, path, value string, daysAgo int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	if daysAgo > 0 {
		when := time.Now().Add(-time.Duration(daysAgo) * 24 * time.Hour)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
}
func TestStorageInventoryFindsMissingOrphansAndRecoverableParts(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	own := createRecording(t, st, root, "storage-own", "done", "owned.mp4")[0]
	missing := filepath.Join(filepath.Dir(own), "missing.mp4")
	if err := st.addRecord(Record{ID: "storage-missing", Status: "done", Files: []Part{{Path: missing, Bytes: 123}}}); err != nil {
		t.Fatal(err)
	}
	storageTestWrite(t, filepath.Join(filepath.Dir(own), "untracked.ts"), "independent footage", 0)
	storageTestWrite(t, filepath.Join(filepath.Dir(own), ".jeyvo", "interrupted", "part-0001.ts.part"), "recoverable video bytes", 0)
	storageTestWrite(t, filepath.Join(filepath.Dir(own), ".jeyvo-concat-23456789.txt"), "file 'example'", 9)
	outside := filepath.Join(t.TempDir(), "foreign-video.mp4")
	storageTestWrite(t, outside, "secret video", 0)
	if err := os.Symlink(outside, filepath.Join(filepath.Dir(own), "foreign-link.mp4")); err != nil {
		t.Skip("symlinks not supported")
	}
	inv, err := mgr.scanStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if inv.MissingCount != 1 || inv.MismatchCount != 0 {
		t.Fatalf("wrong missing/mismatch: %+v", inv)
	}
	if inv.ManagedBytes < 12 || inv.UntrackedBytes < 10 || inv.RecoverableBytes < 10 || inv.ScratchBytes < 10 {
		t.Fatalf("categories not accounted: %+v", inv)
	}
	var found = map[string]bool{}
	for _, f := range inv.Findings {
		found[f.Kind] = true
	}
	for _, kind := range []string{"missing", "untracked", "recoverable", "scratch", "unsafe"} {
		if !found[kind] {
			t.Fatalf("missing finding %s: %+v", kind, inv.Findings)
		}
	}
	if inv.TotalBytes != inv.ManagedBytes+inv.TrashBytes+inv.DeletingBytes+inv.UntrackedBytes+inv.RecoverableBytes+inv.ScratchBytes+inv.OtherBytes {
		t.Fatal("sizes do not add up")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("external file altered %v", err)
	}
}

func TestStorageScanSizeMismatchAndActiveFileNotMissing(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	owned := createRecording(t, st, root, "wrong-size", "done", "wrong.ts")[0]
	if err := os.WriteFile(owned, []byte("SHORT"), 0600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "pending.ts")
	if err := st.addRecord(Record{ID: "active-storage", Status: "recording", Files: []Part{{Path: missing, Bytes: 800}}}); err != nil {
		t.Fatal(err)
	}
	inv, err := mgr.scanStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if inv.MismatchCount != 1 || inv.MissingCount != 0 {
		t.Fatalf("wrong warnings: %+v", inv)
	}
}

func TestStorageCleanupPreviewConfirmPreservesMedia(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	own := createRecording(t, st, root, "storage-trash", "done", "owned.mp4")[0]
	scratch := filepath.Join(filepath.Dir(own), ".jeyvo-concat-12345678.txt")
	storageTestWrite(t, scratch, "file 'source'", 14)
	part := filepath.Join(filepath.Dir(own), "part-0001.mp4.part")
	storageTestWrite(t, part, "must survive", 14)
	orphan := filepath.Join(filepath.Dir(own), "unlisted.mp4")
	storageTestWrite(t, orphan, "must survive", 14)
	if err := st.change(func(d *DiskState) error {
		d.Settings.ScratchRetentionDays = 7
		d.Settings.TrashRetentionDays = 7
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if status, data := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/storage-trash", `{"mode":"trash"}`); status != 200 {
		t.Fatalf("trash %d: %v", status, data)
	}
	tentry, err := st.loadTrash("storage-trash")
	if err != nil {
		t.Fatal(err)
	}
	tentry.CreatedAt = time.Now().Add(-10 * 24 * time.Hour)
	raw, _ := json.Marshal(tentry)
	if err := os.WriteFile(st.trashFile("storage-trash"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	status, preview := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{}`)
	if status != 200 || int(preview["trash_count"].(float64)) != 1 || int(preview["scratch_count"].(float64)) != 1 {
		t.Fatalf("preview %d %#v", status, preview)
	}
	token := preview["token"].(string)
	status, out := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup", `{"token":"`+token+`"}`)
	if status != 200 || int(out["trash_removed"].(float64)) != 1 || int(out["scratch_removed"].(float64)) != 1 {
		t.Fatalf("cleanup %d %#v", status, out)
	}
	for _, path := range []string{part, orphan} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("user video lost %s: %v", path, err)
		}
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("stale scratch remains %v", err)
	}
	if _, err := st.loadTrash("storage-trash"); !os.IsNotExist(err) {
		t.Fatalf("expired trash remains %v", err)
	}
	// An old confirmation is not a reusable blanket deletion permission.
	if status, _ := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup", `{"token":"`+token+`"}`); status != 409 {
		t.Fatalf("token replay: %d", status)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatalf("staged trash video still present %v", err)
	}
}

func TestStorageCleanupRejectsModifiedScratchAndSymlink(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	if err := st.change(func(d *DiskState) error { d.Settings.ScratchRetentionDays = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, ".jeyvo-concat-19780298.txt")
	storageTestWrite(t, scratch, "playlist", 14)
	status, p := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{}`)
	if status != 200 || int(p["scratch_count"].(float64)) != 1 {
		t.Fatalf("preview %d %#v", status, p)
	}
	// Replace the authorized path after preview. The implementation must
	// refuse the changed file instead of deleting whatever is at that path.
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	storageTestWrite(t, scratch, "another new playlist", 0)
	status, out := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup", `{"token":"`+p["token"].(string)+`"}`)
	if status != 200 || int(out["scratch_removed"].(float64)) != 0 || len(out["errors"].([]any)) == 0 {
		t.Fatalf("changed file removed %d %#v", status, out)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatal(err)
	}
	// A link into a different folder is not eligible for automatic cleanup.
	external := filepath.Join(t.TempDir(), ".jeyvo-concat-1848484.txt")
	storageTestWrite(t, external, "user content", 20)
	if err := os.Symlink(filepath.Dir(external), filepath.Join(root, "linked")); err == nil {
		status, p = requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{}`)
		if status != 200 || int(p["scratch_count"].(float64)) != 0 {
			t.Fatalf("link followed: %d %#v", status, p)
		}
		if _, err := os.Stat(external); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStorageCleanupOptInAndBusyQueue(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	scratch := filepath.Join(root, ".jeyvo-concat-2983928.txt")
	storageTestWrite(t, scratch, "do not delete", 30)
	status, p := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{}`)
	if status != 200 || int(p["scratch_count"].(float64)) != 0 {
		t.Fatalf("default must be opt-in: %#v", p)
	}
	if n, err := mgr.sweepOldScratch(context.Background()); err != nil || n != 0 {
		t.Fatalf("unrequested cleanup: %d %v", n, err)
	}
	if err := st.change(func(d *DiskState) error { d.Settings.ScratchRetentionDays = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.queue.Enqueue(jobs.Job{ID: "encoding-running", Kind: jobs.Transcode, RecordID: "unrelated"}); err != nil {
		t.Fatal(err)
	}
	status, p = requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{}`)
	if status != 200 || int(p["scratch_count"].(float64)) != 0 {
		t.Fatalf("must not collect while queue is pending: %#v", p)
	}
	if n, err := mgr.sweepOldScratch(context.Background()); n != 0 || err != nil {
		t.Fatalf("busy cleanup %d: %v", n, err)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatal(err)
	}
}

func TestStorageAPIOriginAndBodyValidation(t *testing.T) {
	_, _, srv, _ := deleteFixture(t)
	req, err := http.NewRequest("POST", srv.URL+"/api/storage/cleanup/preview", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("foreign origin %d", res.StatusCode)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup/preview", `{"anything":1}`); code != 400 {
		t.Fatalf("unknown preview fields: %d", code)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/storage/cleanup", `{"path":"/file.mp4"}`); code != 400 {
		t.Fatalf("unsafe path request: %d", code)
	}
	if code, _ := requestLibrary44(t, srv.URL, "GET", "/api/storage/scan", ""); code != 200 {
		t.Fatalf("scan unavailable: %d", code)
	}
}

func TestStoragePurgeCrashRecoveryCompletesWithoutLostStartup(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "purge-interrupted", "done", "part-one.mp4", "part-two.mp4")
	if code, obj := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/purge-interrupted", `{"mode":"trash"}`); code != 200 {
		t.Fatalf("trash %d: %#v", code, obj)
	}
	tentry, err := st.loadTrash("purge-interrupted")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a power cut after the durable purge tombstone and first remove.
	tentry.Purging = true
	raw, _ := json.Marshal(tentry)
	if err := os.WriteFile(st.trashFile("purge-interrupted"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(tentry.Moves[0].Staged); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/trash/purge-interrupted/restore", `{}`); code != 409 {
		t.Fatalf("restored partially purged recording: %d", code)
	}
	restarted, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatalf("startup after purge interruption: %v", err)
	}
	if _, err := restarted.loadTrash("purge-interrupted"); !os.IsNotExist(err) {
		t.Fatalf("purge manifest remained: %v", err)
	}
	for _, move := range tentry.Moves {
		if _, err := os.Stat(move.Staged); !os.IsNotExist(err) {
			t.Fatalf("staged media not cleared: %v", err)
		}
		if _, err := os.Stat(move.From); !os.IsNotExist(err) {
			t.Fatalf("video unexpectedly restored: %v", err)
		}
	}
}

func TestStoragePurgeRefusesSymlinkInStagingPath(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "purge-linked", "done", "owned.mp4")
	if code, obj := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/purge-linked", `{"mode":"trash"}`); code != 200 {
		t.Fatalf("trash %d: %#v", code, obj)
	}
	tentry, err := st.loadTrash("purge-linked")
	if err != nil {
		t.Fatal(err)
	}
	stagedDir := filepath.Dir(tentry.Moves[0].Staged)
	other := t.TempDir()
	if err := os.Rename(stagedDir, filepath.Join(other, "actual")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "actual"), stagedDir); err != nil {
		t.Skip("symlink unsupported")
	}
	// Permanent deletion should not follow the redirect or mark the item as purging.
	if code, _ := requestLibrary44(t, srv.URL, "DELETE", "/api/trash/purge-linked", `{}`); code != 409 {
		t.Fatalf("symlink stage deletion accepted: %d", code)
	}
	current, err := st.loadTrash("purge-linked")
	if err != nil {
		t.Fatal(err)
	}
	if current.Purging {
		t.Fatal("tombstone committed before staging validation")
	}
	if _, err := os.Stat(filepath.Join(other, "actual", filepath.Base(tentry.Moves[0].Staged))); err != nil {
		t.Fatal(err)
	}
}

func TestStorageBulkVerificationUsesExistingQueue(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	createRecording(t, st, root, "verify-one", "done", "one.mp4")
	createRecording(t, st, root, "verify-two", "done", "two.mp4")
	createRecording(t, st, root, "verify-checked", "done", "checked.mp4")
	for _, rec := range st.read().Recordings {
		if rec.ID == "verify-checked" {
			rec.Verification.Status = "verified"
			if err := st.updateRecord(rec); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := mgr.queue.Enqueue(jobs.Job{ID: "verify-in-progress", Kind: jobs.Verify, RecordID: "verify-two"}); err != nil {
		t.Fatal(err)
	}
	status, result := requestLibrary44(t, srv.URL, "POST", "/api/storage/verify", `{"mode":"fast","limit":20}`)
	if status != 202 || result["queued"].(float64) != 1 || result["skipped"].(float64) != 1 {
		t.Fatalf("batch verify: %d %#v", status, result)
	}
	count := 0
	for _, job := range mgr.queue.List() {
		if job.Kind == jobs.Verify {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("jobs = %d, want 2", count)
	}
	for _, payload := range []string{`{"mode":"invalid","limit":1}`, `{"mode":"full","limit":50}`, `{"mode":"fast","limit":0}`, `{"mode":"fast","limit":1,"file":"/secret"}`} {
		if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/storage/verify", payload); code < 400 {
			t.Fatalf("accepted %s: %d", payload, code)
		}
	}
}
