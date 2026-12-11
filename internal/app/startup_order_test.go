package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestStartupRecoveryRunsBeforeQueueConsumers(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{})
	defer func() { cancel(); m.wait() }()
	_, err = m.queue.Enqueue(jobs.Job{ID: "notify_startup_probe", Kind: jobs.Notify, Body: "some message"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	j, err := m.queue.Get("notify_startup_probe")
	if err != nil {
		t.Fatal(err)
	}
	if j.Attempts != 0 {
		t.Fatalf("worker raced startup migration: %+v", j)
	}
}
