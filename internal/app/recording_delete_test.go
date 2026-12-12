package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func deleteFixture(t *testing.T) (*Store, *Manager, *httptest.Server, string) {
	t.Helper()
	base := t.TempDir()
	st, err := newStore(filepath.Join(base, "data"))
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "records")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := st.change(func(d *DiskState) error { d.Settings.RecordingsDir = root; return nil }); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), st, http.DefaultClient)
	srv := httptest.NewServer(newHandler(st, mgr, http.DefaultClient, webui.Static()))
	t.Cleanup(srv.Close)
	return st, mgr, srv, root
}
func createRecording(t *testing.T, st *Store, root, id, status string, filenames ...string) []string {
	t.Helper()
	var paths []string
	var parts []Part
	for _, filename := range filenames {
		path := filepath.Join(root, "channel", "2026-10-14", filename)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("sample video"), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		parts = append(parts, Part{Path: path, Bytes: 12})
	}
	if err := st.addRecord(Record{ID: id, Name: "Неля", Title: "Тест", Status: status, Files: parts}); err != nil {
		t.Fatal(err)
	}
	return paths
}
func requestDelete(t *testing.T, srv *httptest.Server, id, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/recordings/"+id, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var data map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		t.Fatal(err)
	}
	s, _ := data["error"].(string)
	return resp.StatusCode, s
}
func TestDeleteRecordingHistoryOnlyPersistsAcrossRestart(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	paths := createRecording(t, st, root, "rec-history", "done", "a.mp4")
	if code, e := requestDelete(t, srv, "rec-history", `{"mode":"history"}`); code != 200 {
		t.Fatalf("%d %s", code, e)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatalf("history-only removed file: %v", err)
	}
	if len(st.read().Recordings) != 0 {
		t.Fatal("history record remained")
	}
	restored, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.read().Recordings) != 0 {
		t.Fatal("deleted record resurrected on restart")
	}
}

func TestDeleteRecordingWithMissingMedia(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	files := createRecording(t, st, root, "stale", "done", "a.mp4", "b.mp4")
	check := func(want string) {
		t.Helper()
		resp, err := srv.Client().Get(srv.URL + "/api/recordings/stale?check_files=1")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var data map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || data["file_issue"] != want {
			t.Fatalf("status %d, file_issue=%v, want %q", resp.StatusCode, data["file_issue"], want)
		}
	}
	check("")
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	check("partial")
	for _, mode := range []string{"disk", "trash"} {
		if code, msg := requestDelete(t, srv, "stale", `{"mode":"`+mode+`"}`); code != 409 || msg == "Запись не найдена" {
			t.Fatalf("%s: %d %s", mode, code, msg)
		}
	}
	if err := os.Remove(files[1]); err != nil {
		t.Fatal(err)
	}
	check("missing")
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	check("offline")
	if len(st.read().Recordings) != 1 {
		t.Fatal("preflight or failed file deletion removed the record")
	}
	if err := os.Remove(filepath.Join(st.historyDir, historyFileName("stale"))); err != nil {
		t.Fatal(err)
	}
	if code, msg := requestDelete(t, srv, "stale", `{"mode":"history"}`); code != 200 {
		t.Fatalf("%d %s", code, msg)
	}
	restored, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.read().Recordings) != 0 {
		t.Fatal("stale record reappeared after restart")
	}
}

func TestDeleteRecordingDiskRemovesOnlyNamedFiles(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	paths := createRecording(t, st, root, "rec-disk", "done", "part01.mp4", "part02.mp4")
	untouched := filepath.Join(filepath.Dir(paths[0]), "other.mp4")
	if err := os.WriteFile(untouched, []byte("DO NOT DELETE"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, e := requestDelete(t, srv, "rec-disk", `{"mode":"disk"}`); code != 200 {
		t.Fatalf("%d %s", code, e)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("file not removed: %s %v", p, err)
		}
	}
	if _, err := os.Stat(untouched); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
	if len(st.read().Recordings) != 0 {
		t.Fatal("disk deleted but history remained")
	}
}
func TestDeleteRecordingRejectsActiveOutsideSymlinkAndPending(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	active := createRecording(t, st, root, "rec-active", "recording", "live.ts")
	if code, _ := requestDelete(t, srv, "rec-active", `{"mode":"history"}`); code != 409 {
		t.Fatalf("active delete allowed: %d", code)
	}
	if _, err := os.Stat(active[0]); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(root), "private.mp4")
	if err := os.WriteFile(outside, []byte("KEEP"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "rec-outside", Status: "done", Files: []Part{{Path: outside}}}); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestDelete(t, srv, "rec-outside", `{"mode":"disk"}`); code != 409 {
		t.Fatalf("outside deletion allowed: %d", code)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.mp4")
	if err := os.Symlink(outside, link); err == nil {
		if err := st.addRecord(Record{ID: "rec-link", Status: "done", Files: []Part{{Path: link}}}); err != nil {
			t.Fatal(err)
		}
		if code, _ := requestDelete(t, srv, "rec-link", `{"mode":"disk"}`); code != 409 {
			t.Fatalf("symlink deletion allowed: %d", code)
		}
	}
	pending := createRecording(t, st, root, "rec-pending", "incomplete", "pending.ts")
	if _, err := mgr.queue.Enqueue(jobs.Job{ID: "finalize_rec-pending", Kind: jobs.Finalize, RecordID: "rec-pending"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestDelete(t, srv, "rec-pending", `{"mode":"history"}`); code != 409 {
		t.Fatalf("pending delete allowed: %d", code)
	}
	if _, err := os.Stat(pending[0]); err != nil {
		t.Fatal(err)
	}
	if err := mgr.queue.PausePending("finalize_rec-pending"); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestDelete(t, srv, "rec-pending", `{"mode":"disk"}`); code != 409 {
		t.Fatalf("paused job permitted recording deletion: HTTP %d", code)
	}
	if _, err := os.Stat(pending[0]); err != nil {
		t.Fatal("paused deletion changed source", err)
	}
}
func TestDeleteRecordingRejectsMissingInvalidAndUnknown(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	files := createRecording(t, st, root, "rec-keep", "done", "keep.mp4")
	for _, tc := range []struct {
		id, body string
		code     int
	}{
		{"rec-keep", `{"mode":"all"}`, 400},
		{"rec-keep", `{}`, 400},
		{"rec-keep", `{"mode":"disk","extra":true}`, 400},
		{"rec-missing", `{"mode":"history"}`, 404},
		{"rec-keep", `{"mode":"disk"}`, 200},
	} {
		if code, e := requestDelete(t, srv, tc.id, tc.body); code != tc.code {
			t.Fatalf("%s %s: got %d want %d: %s", tc.id, tc.body, code, tc.code, e)
		}
	}
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Fatalf("disk file survived: %v", err)
	}
}

func TestDeletionJournalRestoresFilesWhenHistoryStillExists(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	files := createRecording(t, st, root, "rec-crash-before", "done", "first.mp4", "second.mp4")
	stageDir := filepath.Join(root, ".jeyvo-deleting", "staged")
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		t.Fatal(err)
	}
	journal := deletionJournal{RecordID: "rec-crash-before", Root: root}
	for i, file := range files {
		staged := filepath.Join(stageDir, []string{"a.mp4", "b.mp4"}[i])
		journal.Moves = append(journal.Moves, deletionMove{From: file, Staged: staged})
		if err := os.Rename(file, staged); err != nil {
			t.Fatal(err)
		}
	}
	writeDeletionJournal(t, st, journal)
	recovered, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.read().Recordings) != 1 {
		t.Fatal("record lost during rollback")
	}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("recorded file not restored: %v", err)
		}
	}
}
func TestDeletionJournalCompletesRemovalWhenHistoryAlreadyCommitted(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	files := createRecording(t, st, root, "rec-crash-after", "done", "movie.mp4")
	stageDir := filepath.Join(root, ".jeyvo-deleting", "staged")
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stageDir, "a.mp4")
	if err := os.Rename(files[0], staged); err != nil {
		t.Fatal(err)
	}
	writeDeletionJournal(t, st, deletionJournal{RecordID: "rec-crash-after", Root: root, Moves: []deletionMove{{From: files[0], Staged: staged}}})
	if err := st.removeRecord("rec-crash-after"); err != nil {
		t.Fatal(err)
	}
	recovered, err := newStore(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.read().Recordings) != 0 {
		t.Fatal("record resurrected after deletion")
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged file not removed: %v", err)
	}
}
func writeDeletionJournal(t *testing.T, st *Store, j deletionJournal) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(st.file), "deletions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}
