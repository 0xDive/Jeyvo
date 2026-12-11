package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestCancelActiveFinalizationRetainsSources(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "input.ts")
	if err := os.WriteFile(source, []byte("original chunks"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "active", Status: "finalizing", OutputStem: filepath.Join(root, "output"), Files: []Part{{Path: source, Bytes: 15}}}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	start := make(chan struct{})
	m.testFinalize = func(ctx context.Context, _ *Record, _ Settings) { close(start); <-ctx.Done() }
	opts, _ := json.Marshal(snapshotProcessing(defaultSettings(root)))
	if _, err := m.queue.Enqueue(jobs.Job{ID: finalizeID(rec.ID), Kind: jobs.Finalize, RecordID: rec.ID, Body: string(opts)}); err != nil {
		t.Fatal(err)
	}
	m.startBackgroundWorkers()
	select {
	case <-start:
	case <-time.After(4 * time.Second):
		t.Fatal("finalizer did not start")
	}
	if err := m.cancelJob(finalizeID(rec.ID)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j, _ := m.queue.Get(finalizeID(rec.ID))
		if j.State == jobs.Failed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := m.queue.Get(finalizeID(rec.ID))
	if job.State != jobs.Failed {
		t.Fatal("job was not cancelled", job)
	}
	if raw, err := os.ReadFile(source); err != nil || string(raw) != "original chunks" {
		t.Fatal("source damaged", err)
	}
	cancel()
	m.wait()
}
