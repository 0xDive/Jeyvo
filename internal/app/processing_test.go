package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func awaitJobState(t *testing.T, m *Manager, id string, want jobs.State, timeout time.Duration) jobs.Job {
	t.Helper()
	limit := time.Now().Add(timeout)
	for time.Now().Before(limit) {
		job, err := m.queue.Get(id)
		if err == nil && job.State == want {
			return job
		}
		time.Sleep(12 * time.Millisecond)
	}
	last, _ := m.queue.Get(id)
	t.Fatalf("job %s never reached %s (got %s)", id, want, last.State)
	return jobs.Job{}
}

func TestDispatcherDoesNotPretendQueuedJobsAreRunning(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(root, "part.ts")
	if err := os.WriteFile(input, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two", "three"} {
		rec := Record{ID: id, Name: id, Status: "finalizing", OutputStem: filepath.Join(root, id), Files: []Part{{Path: input, Bytes: 9}}}
		if err := st.addRecord(rec); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); m.wait() }()
	started := make(chan string, 3)
	release := make(chan struct{})
	m.testFinalize = func(_ context.Context, r *Record, _ Settings) {
		started <- r.ID
		if r.ID == "one" {
			<-release
		}
	}
	cfg, _ := json.Marshal(snapshotProcessing(defaultSettings(root)))
	for _, id := range []string{"one", "two", "three"} {
		if _, err := m.queue.Enqueue(jobs.Job{ID: finalizeID(id), Kind: jobs.Finalize, RecordID: id, Body: string(cfg), EndState: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	// Force first task to win, then change priority of the two pending tasks.
	if err := m.queue.SetPriority(finalizeID("one"), 7); err != nil {
		t.Fatal(err)
	}
	m.startBackgroundWorkers()
	select {
	case id := <-started:
		if id != "one" {
			t.Fatalf("unexpected first %s", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	awaitJobState(t, m, finalizeID("one"), jobs.Running, time.Second)
	for _, id := range []string{"two", "three"} {
		job, _ := m.queue.Get(finalizeID(id))
		if job.State != jobs.Pending || job.Attempts != 0 {
			t.Fatal("phantom running job", job)
		}
	}
	if err := m.queue.SetPriority(finalizeID("three"), 9); err != nil {
		t.Fatal(err)
	}
	if err := m.cancelJob(finalizeID("two")); err != nil {
		t.Fatal(err)
	}
	awaitJobState(t, m, finalizeID("two"), jobs.Failed, time.Second)
	close(release)
	select {
	case id := <-started:
		if id != "three" {
			t.Fatal("global priority violated", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("next task did not start")
	}
	awaitJobState(t, m, finalizeID("three"), jobs.Done, 3*time.Second)
	if b, err := os.ReadFile(input); err != nil || string(b) != "untouched" {
		t.Fatal("source modified", err)
	}
	cancel()
}

func TestCancelBeforeWorkerRegistersContext(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	id := "transcode_race"
	_, _ = m.queue.Enqueue(jobs.Job{ID: id, Kind: jobs.Transcode})
	if _, ok, err := m.queue.ClaimMedia(time.Hour); err != nil || !ok {
		t.Fatal(err)
	}
	if err := m.cancelJob(id); err != nil {
		t.Fatal(err)
	}
	// The shared processor must notice the durable cancellation even when
	// it arrives before the handler's context is registered.
	called := false
	claimed, err := m.queue.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	res := (jobs.Processor{
		Queue: m.queue, Registry: m.jobRegistry,
		Execute: func(context.Context, jobs.Job) error { called = true; return nil },
	}).Process(context.Background(), claimed)
	if called || res.Outcome != jobs.OutcomeCancelled {
		t.Fatalf("late cancellation ignored: %+v handler=%v", res, called)
	}
	if got, _ := m.queue.Get(id); got.State != jobs.Failed {
		t.Fatalf("cancel not acknowledged: %+v", got)
	}
}

func TestProcessingAPIDisplaysPositionsAndRejectsPendingRetry(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	for _, j := range []jobs.Job{{ID: "fin", Kind: jobs.Finalize}, {ID: "trans", Kind: jobs.Transcode}} {
		if _, err := m.queue.Enqueue(j); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.queue.SetPriority("trans", 8); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	var result struct {
		Jobs []map[string]any `json:"jobs"`
	}
	res, err := srv.Client().Get(srv.URL + "/api/jobs")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(result.Jobs) != 2 || result.Jobs[0]["id"] != "trans" || result.Jobs[0]["queue_position"] != float64(1) {
		t.Fatal("queue order does not match dispatcher", result.Jobs)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/jobs/trans/retry", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 409 {
		t.Fatalf("pending retry should explain already queued: %d", res.StatusCode)
	}
	req, _ = http.NewRequest("POST", srv.URL+"/api/jobs/trans/cancel", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 202 {
		t.Fatalf("cancel pending request: %d", res.StatusCode)
	}
	if job, _ := m.queue.Get("trans"); job.State != jobs.Failed {
		t.Fatal("pending job not cancelled", job)
	}
	// Explicit errors can now be retried; no pending duplicates.
	req, _ = http.NewRequest("POST", srv.URL+"/api/jobs/trans/retry", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("failed job cannot be retried")
	}
	if _, ok, _ := m.queue.ClaimMedia(time.Hour); !ok {
		t.Fatal(errors.New("queue stopped after retry"))
	}
}

func TestCancelledJobIsNotReportedAsProcessingError(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	if _, err = m.queue.Enqueue(jobs.Job{ID: "cancel_test", Kind: jobs.Transcode}); err != nil {
		t.Fatal(err)
	}
	if err = m.cancelJob("cancel_test"); err != nil {
		t.Fatal(err)
	}
	counts := queueSnapshot(m.queue, nil)["counts"].(map[string]int)
	if counts["cancelled"] != 1 || counts["failed"] != 0 {
		t.Fatalf("cancel should not be a failure: %#v", counts)
	}
	stats := m.metrics.Snapshot(m)
	observed := stats["jobs"].(map[string]int)
	if observed["cancelled"] != 1 || observed["failed"] != 0 {
		t.Fatalf("dashboard marks user cancel as failure: %#v", observed)
	}
}
