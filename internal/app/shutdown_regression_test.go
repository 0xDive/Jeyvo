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

func TestCancelledProcessingKeepsJobForNextStart(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	fragment := filepath.Join(dir, "part-0001.ts")
	if err = os.WriteFile(fragment, []byte("sample input"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "cancelled_record", Name: "Live", Status: "finalizing", Files: []Part{{Path: fragment, Bytes: 12}}, StartedAt: time.Now()}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{})
	entered := make(chan struct{})
	m.testFinalize = func(workerContext context.Context, _ *Record, _ Settings) {
		close(entered)
		<-workerContext.Done()
	}
	m.startBackgroundWorkers()
	if err = m.enqueueFinalize(rec, st.read().Settings, "done", "HLS #EXT-X-ENDLIST"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("finalizer not started")
	}
	cancel()
	stopped := make(chan struct{})
	go func() { m.wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown waits for blocked processing")
	}
	q, err := jobs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := q.Claim(jobs.Finalize, time.Minute)
	if err != nil || !ok || j.ID != finalizeID(rec.ID) {
		t.Fatalf("processing job not resumed: %+v %v %v", j, ok, err)
	}
	if _, err := os.Stat(fragment); err != nil {
		t.Fatalf("source discarded on shutdown: %v", err)
	}
}
