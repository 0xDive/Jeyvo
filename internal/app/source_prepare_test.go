package app

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func makeVerifiedPart4640(t *testing.T, root, id string) (string, []byte) {
	t.Helper()
	sample, e := os.ReadFile("testdata/avc_aac.ts")
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(root, ".jeyvo", id)
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "part-0001.ts.part")
	raw := append(append([]byte(nil), sample...), []byte("incomplete and unconfirmed network bytes")...)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = saveSegmentCheckpoint(path, Part{Path: path, Bytes: int64(len(sample)), Duration: 3}, 1, 100, 0, sample); e != nil {
		t.Fatal(e)
	}
	return path, sample
}

func TestVerifiedTSPartPreparedWithoutMutationAndQueuedOnce(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	input, expected := makeVerifiedPart4640(t, root, "r4640")
	rec := Record{ID: "r4640", Name: "Example", Status: "incomplete", OutputStem: filepath.Join(root, "r4640-recording"), Files: []Part{{Path: input, Bytes: int64(len(expected)) + 32}}, RecordingsRoot: root}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	if code, data := requestLibrary44(t, srv.URL, "GET", "/api/recovery/records", ""); code != 200 || data["total"] != float64(1) {
		t.Fatalf("candidates: %d %#v", code, data)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recovery/prepare", `{"record_id":"r4640","confirm":false}`); code != 400 {
		t.Fatalf("unconfirmed prepare: %d", code)
	}
	if code, data := requestLibrary44(t, srv.URL, "POST", "/api/recovery/prepare", `{"record_id":"r4640","confirm":true}`); code != 202 {
		t.Fatalf("prepare not enqueued: %d %#v", code, data)
	}
	j := mgr.queue.List()[0]
	if j.Kind != jobs.PrepareSources {
		t.Fatal("incorrect job", j)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recovery/prepare", `{"record_id":"r4640","confirm":true}`); code != 409 {
		t.Fatalf("duplicate prepare: %d", code)
	}
	if err := mgr.prepareRecoverySources(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	p := mgr.progressSnapshot()[j.ID]
	if p.Mode != "native" || p.Bytes != int64(len(expected)) || p.TotalBytes != int64(len(expected)) || p.Percent != 100 {
		t.Fatalf("source preparation must report confirmed copied bytes, got %+v", p)
	}
	saved := st.read().Recordings[0]
	if len(saved.Files) != 1 || len(saved.SourceFiles) != 1 || saved.SourceFiles[0].Path != input || saved.Files[0].Path == input {
		t.Fatalf("source provenance missing: %+v", saved)
	}
	clean, err := os.ReadFile(saved.Files[0].Path)
	if err != nil || !bytes.Equal(clean, expected) {
		t.Fatalf("staged TS not committed prefix: %v / %d", err, len(clean))
	}
	raw, err := os.ReadFile(input)
	if err != nil || !bytes.HasSuffix(raw, []byte("incomplete and unconfirmed network bytes")) {
		t.Fatalf("original source mutated: %v", err)
	}
	if _, err = os.Stat(checkpointFile(input)); err != nil {
		t.Fatalf("original checkpoint removed: %v", err)
	}
	if err = mgr.prepareRecoverySources(context.Background(), j); err != nil {
		t.Fatalf("resumable prepare: %v", err)
	}
	count := 0
	for _, q := range mgr.queue.List() {
		if q.Kind == jobs.Repair {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one repair job, found %d", count)
	}
	paths, err := removableRecordFiles(saved, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if p == input {
			t.Fatal("original .part included in automatic deletion")
		}
	}
	if len(paths) != 1 {
		t.Fatalf("expected staged source to be tracked: %+v", paths)
	}
	archive, err := (&API{store: st, manager: mgr}).recordReport(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range reader.File {
		if f.Name == "passport.json" {
			found = true
		}
	}
	if !found {
		t.Fatal("diagnostics did not contain quality passport")
	}
	if strings.Contains(string(archive), root) {
		t.Fatal("diagnostic archive leaked filesystem root")
	}
}

func TestTamperedCheckpointCannotBecomeRecoveredVideo(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	path, original := makeVerifiedPart4640(t, root, "bad4640")
	rec := Record{ID: "bad4640", Status: "incomplete", Files: []Part{{Path: path}}, RecordingsRoot: root}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.WriteAt([]byte{0x00}, int64(len(original)-1)); e != nil {
		t.Fatal(e)
	}
	f.Close()
	candidate := recoveryCandidate(rec, st.read().Settings, false)
	if candidate.CanPrepare {
		t.Fatal("tampered checkpoint authorized for prepare")
	}
	job := jobs.Job{ID: "salvage_bad", RecordID: rec.ID, Kind: jobs.PrepareSources}
	if err := mgr.prepareRecoverySources(context.Background(), job); err == nil {
		t.Fatal("tampered source accepted")
	}
	if st.read().Recordings[0].Files[0].Path != path {
		t.Fatal("record pointer changed despite failed validation")
	}
}
