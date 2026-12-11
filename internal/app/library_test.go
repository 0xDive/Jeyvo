package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func requestLibrary44(t *testing.T, srvURL, method, endpoint, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srvURL+endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var result map[string]any
	if err = json.NewDecoder(res.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, result
}

func TestTrashRestoreSurvivesRestart(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	paths := createRecording(t, st, root, "recoverable", "done", "one.mp4", "two.mp4")
	code, data := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/recoverable", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatalf("trash HTTP %d: %#v", code, data)
	}
	for _, file := range paths {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("file was not moved: %s: %v", file, err)
		}
	}
	if len(st.read().Recordings) != 0 {
		t.Fatal("trash left recording in library")
	}
	restarted, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.listTrash()) != 1 {
		t.Fatal("trash not durable across restart")
	}
	code, data = requestLibrary44(t, srv.URL, "POST", "/api/trash/recoverable/restore", `{}`)
	if code != 200 {
		t.Fatalf("restore HTTP %d: %#v", code, data)
	}
	for _, file := range paths {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("restore did not return %s: %v", file, err)
		}
	}
	if len(st.read().Recordings) != 1 || len(st.listTrash()) != 0 {
		t.Fatal("restored record/trash inconsistent")
	}
}

func TestTrashRejectsActiveAndExternalFiles(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "active", "recording", "recording.mp4")
	if code, _ := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/active", `{"mode":"trash"}`); code != 409 {
		t.Fatalf("active status=%d", code)
	}
	external := filepath.Join(t.TempDir(), "outside.mp4")
	if err := os.WriteFile(external, []byte("DO NOT TOUCH"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "foreign", Status: "done", Files: []Part{{Path: external, Bytes: 12}}}); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/foreign", `{"mode":"trash"}`); code != 409 {
		t.Fatalf("external status=%d", code)
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("external file altered: %v", err)
	}
}

func TestTrashRestoreRefusesOverwrite(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	paths := createRecording(t, st, root, "collision", "done", "one.mp4")
	code, _ := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/collision", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatal(code)
	}
	if err := os.WriteFile(paths[0], []byte("NEW FILE"), 0600); err != nil {
		t.Fatal(err)
	}
	code, _ = requestLibrary44(t, srv.URL, "POST", "/api/trash/collision/restore", `{}`)
	if code != 409 {
		t.Fatalf("collision status=%d", code)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil || string(raw) != "NEW FILE" {
		t.Fatal("collision overwrote a file")
	}
	if len(st.listTrash()) != 1 {
		t.Fatal("lost recoverable files")
	}
}

func TestRecordDetailAndVerificationQueue(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	file := filepath.Join(root, "channel", "valid.ts")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "inspect", Name: "Stream", Status: "done", Files: []Part{{Path: file, Bytes: int64(len(raw))}}}); err != nil {
		t.Fatal(err)
	}
	code, data := requestLibrary44(t, srv.URL, "GET", "/api/recordings/inspect", "")
	if code != 200 || data["record"] == nil {
		t.Fatalf("detail status=%d %#v", code, data)
	}
	code, data = requestLibrary44(t, srv.URL, "POST", "/api/recordings/inspect/verify", `{"mode":"fast"}`)
	if code != 202 {
		t.Fatalf("verify status=%d %#v", code, data)
	}
	if mgr.queue == nil || len(mgr.queue.List()) == 0 {
		t.Fatal("verification task not persisted")
	}
}

func TestTrashRecoversAfterPartialMove(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	files := createRecording(t, st, root, "crash-stage", "done", "a.mp4", "b.mp4")
	stage := filepath.Join(root, ".jeyvo-trash", "interrupted")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	entry := trashEntry{Record: st.read().Recordings[0], Root: root, CreatedAt: time.Now().UTC(), Moves: []deletionMove{
		{From: files[0], Staged: filepath.Join(stage, "000.mp4")}, {From: files[1], Staged: filepath.Join(stage, "001.mp4")},
	}}
	if err := os.MkdirAll(st.trashDir(), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.trashFile("crash-stage"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(files[0], entry.Moves[0].Staged); err != nil {
		t.Fatal(err)
	}
	restarted, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.listTrash()) != 0 {
		t.Fatal("an unfinished move was left in trash")
	}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	}
}
func TestRecoveryThroughQueuePreservesParts(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	stem := filepath.Join(root, "channel", "2026-10-14", "stream")
	folder := stem + " - parts"
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var parts []Part
	for i := 1; i <= 2; i++ {
		path := filepath.Join(folder, fmt.Sprintf("часть %02d.ts", i))
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, Part{Path: path, Bytes: int64(len(raw))})
	}
	rec := Record{ID: "fix-from-web", Name: "Неля", Status: "incomplete", OutputStem: stem, CaptureEndState: "done", Files: parts}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	code, data := requestLibrary44(t, srv.URL, "POST", "/api/recordings/fix-from-web/recover", `{"encoder":"copy"}`)
	if code != 202 {
		t.Fatalf("repair enqueue: %d %#v", code, data)
	}
	job, ok, err := mgr.queue.Claim(jobs.Repair, 15*time.Minute)
	if err != nil || !ok {
		t.Fatalf("repair claim: %v %t", err, ok)
	}
	if err := mgr.repairRecord(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	result := st.read().Recordings[0]
	if len(result.Files) != 1 || result.Files[0].Path != stem+".mp4" {
		t.Fatalf("unexpected result %#v", result.Files)
	}
	if _, err := os.Stat(stem + ".mp4"); err != nil {
		t.Fatal(err)
	}
	if len(result.SourceFiles) != len(parts) {
		t.Fatalf("recovery originals untracked: %d", len(result.SourceFiles))
	}
	for _, part := range parts {
		if _, err := os.Stat(part.Path); err != nil {
			t.Fatalf("source was deleted: %v", err)
		}
	}
}
func TestLibraryFiltersAcrossPages(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	for i := 0; i < 145; i++ {
		name := "Лена"
		status := "done"
		verified := mediaverify.Result{Status: "verified"}
		if i%3 == 0 {
			name = "Неля"
			status = "incomplete"
			verified.Status = "failed"
		}
		rec := Record{ID: fmt.Sprintf("rec-%03d", i), Name: name, Title: "Стрим", Status: status, Verification: verified}
		if err := st.addRecord(rec); err != nil {
			t.Fatal(err)
		}
	}
	filtered, total := st.recordsPageFiltered(20, 20, "", "incomplete", "Неля", "failed")
	if total != 49 || len(filtered) != 20 {
		t.Fatalf("filters on full history failed: %d %d, root=%s", total, len(filtered), root)
	}
}

func TestTrashRetentionOptIn(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "expired", "done", "old.mp4")
	code, _ := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/expired", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatalf("trash: %d", code)
	}
	trash, err := st.loadTrash("expired")
	if err != nil {
		t.Fatal(err)
	}
	trash.CreatedAt = time.Now().Add(-31 * 24 * time.Hour)
	raw, err := json.Marshal(trash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.trashFile("expired"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if removed, err := st.cleanupExpiredTrash(0, time.Now()); err != nil || removed != 0 {
		t.Fatalf("default purge disabled: %d %v", removed, err)
	}
	if len(st.listTrash()) != 1 {
		t.Fatal("zero retention unexpectedly deleted trash")
	}
	if removed, err := st.cleanupExpiredTrash(90, time.Now()); err != nil || removed != 0 {
		t.Fatalf("90d removed recent trash: %d %v", removed, err)
	}
	if removed, err := st.cleanupExpiredTrash(30, time.Now()); err != nil || removed != 1 {
		t.Fatalf("30d purge: %d %v", removed, err)
	}
	if len(st.listTrash()) != 0 {
		t.Fatal("purged item remains")
	}
	for _, m := range trash.Moves {
		if _, err := os.Stat(m.Staged); !os.IsNotExist(err) {
			t.Fatalf("staged file was not purged: %v", err)
		}
	}
}

// The finalized video is retained, but temporary TS sources may have been
// cleaned up by the pipeline. They must not prevent deleting the real video.
func TestTrashAndDiskDeleteIgnoreMissingHistoricalSourceFiles(t *testing.T) {
	for _, mode := range []string{"trash", "disk"} {
		t.Run(mode, func(t *testing.T) {
			st, _, srv, root := deleteFixture(t)
			id := "missing-sources-" + mode
			paths := createRecording(t, st, root, id, "done", "complete.mp4")
			missing := filepath.Join(root, "stream", "removed-temp-part01.ts")
			record := st.read().Recordings[0]
			record.SourceFiles = []Part{{Path: missing, Bytes: 2345}}
			if err := st.updateRecord(record); err != nil {
				t.Fatal(err)
			}
			code, data := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/"+id, `{"mode":"`+mode+`"}`)
			if code != 200 {
				t.Fatalf("delete %s status=%d %#v", mode, code, data)
			}
			if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
				t.Fatalf("video not moved/deleted: %v", err)
			}
			if mode == "trash" {
				code, data = requestLibrary44(t, srv.URL, "POST", "/api/trash/"+id+"/restore", `{}`)
				if code != 200 {
					t.Fatalf("restore status=%d %#v", code, data)
				}
				if _, err := os.Stat(paths[0]); err != nil {
					t.Fatalf("restore failed: %v", err)
				}
			}
		})
	}
}

// The old crash-recovery test covers interruption before committing history.
// This tests a crash after the history change, but before all video renames.
func TestTrashFinishesPartialMoveAfterHistoryCommit(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	files := createRecording(t, st, root, "half-committed", "done", "one.mp4", "two.mp4")
	entry := trashEntry{Record: st.read().Recordings[0], Root: root, CreatedAt: time.Now().UTC()}
	stage := filepath.Join(root, ".jeyvo-trash", "partial-after-commit")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	for i, file := range files {
		entry.Moves = append(entry.Moves, deletionMove{From: file, Staged: filepath.Join(stage, fmt.Sprintf("%03d.mp4", i))})
	}
	if err := os.MkdirAll(st.trashDir(), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(entry)
	if err := os.WriteFile(st.trashFile("half-committed"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(files[0], entry.Moves[0].Staged); err != nil {
		t.Fatal(err)
	}
	if err := st.removeRecord("half-committed"); err != nil {
		t.Fatal(err)
	}
	restarted, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.listTrash()) != 1 {
		t.Fatal("trash vanished")
	}
	for _, f := range files {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Fatalf("orphan original remains: %s", f)
		}
	}
	for _, m := range entry.Moves {
		if _, err := os.Stat(m.Staged); err != nil {
			t.Fatalf("staged file missing: %v", err)
		}
	}
	// Restoring through the API must now work on both parts, not just the
	// part moved before the crash.
	api := &API{store: restarted}
	if err := api.restoreTrash("half-committed"); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("not restored: %v", err)
		}
	}
}
