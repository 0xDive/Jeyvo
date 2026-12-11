package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// Interrupted processing must retain the capture outcome; otherwise any
// nonempty error reason was previously turned into a successful "done" video.
func TestRecoveryPreservesIncompleteCaptureWithMissingSegments(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(root, "video")
	parts := workDirFor(stem)
	if err = os.MkdirAll(parts, 0700); err != nil {
		t.Fatal(err)
	}
	ts, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parts, "part-0001.ts")
	if err = os.WriteFile(path, ts, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "lost_segments", Name: "Nelya", StartedAt: time.Now(), OutputStem: stem,
		Status: "finalizing", Reason: "Пропущено сегментов HLS: 5", MissingSegments: 5,
		Files: []Part{{Path: path, Bytes: int64(len(ts)), Duration: 2}}}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, &http.Client{})
	m.recoverUnfinishedRecords()
	j, err := m.queue.Get(finalizeID(rec.ID))
	if err != nil {
		t.Fatal(err)
	}
	if j.EndState != "incomplete" {
		t.Fatalf("missing segments were marked complete: %+v", j)
	}
	if j.State != jobs.Pending {
		t.Fatalf("recovered job isn't pending: %v", j.State)
	}
}
