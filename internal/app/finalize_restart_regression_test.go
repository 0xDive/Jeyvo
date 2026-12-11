package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// The media file may already be durably committed, but the final job may
// still be in-flight when a process is terminated. Never pass the completed
// MP4 back to the fragmented MP4 joiner or move it into a ' - parts' folder.
func TestFinalizationRestartDoesNotRejoinCommittedMP4(t *testing.T) {
	folder := t.TempDir()
	st, err := newStore(filepath.Join(folder, "state"))
	if err != nil {
		t.Fatal(err)
	}
	video, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(folder, "Nelya")
	path := stem + ".mp4"
	if err = os.WriteFile(path, video, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "already_merged", Name: "Nelya", Status: "finalizing", OutputStem: stem,
		Files: []Part{{Path: path, Bytes: int64(len(video)), Duration: 11}},
		Bytes: int64(len(video)), StartedAt: time.Now(), DurationSeconds: 11}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, &http.Client{})
	job := jobs.Job{ID: finalizeID(rec.ID), Kind: jobs.Finalize, RecordID: rec.ID,
		Body: `{"output_container":"mp4","video_mode":"copy"}`, EndState: "done", EndReason: "HLS #EXT-X-ENDLIST"}
	if err = m.runFinalize(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	after := st.read().Recordings[0]
	if after.Status != "done" || len(after.Files) != 1 || after.Files[0].Path != path || len(after.RemuxErrors) != 0 {
		t.Fatalf("committed output damaged during restart: %+v", after)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(stem + " - parts"); !os.IsNotExist(err) {
		t.Fatalf("completed output wrongly moved to recovery folder: %v", err)
	}
	if strings.HasSuffix(after.Files[0].Path, "part01.mp4") {
		t.Fatal("unexpected part")
	}
}
