package jobs

import (
	"errors"
	"testing"
	"time"
)

func TestGlobalMediaPriorityAcrossKinds(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []Job{{ID: "finalize_first", Kind: Finalize}, {ID: "repair_second", Kind: Repair}, {ID: "transcode_high", Kind: Transcode}} {
		if _, err := q.Enqueue(j); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.SetPriority("transcode_high", 7); err != nil {
		t.Fatal(err)
	}
	first, ok, err := q.ClaimMedia(time.Hour)
	if err != nil || !ok || first.ID != "transcode_high" {
		t.Fatalf("priority ignored: %+v %v", first, err)
	}
	if next, _ := q.Get("finalize_first"); next.State != Pending || next.Attempts != 0 {
		t.Fatal("queued job appeared running", next)
	}
	if err := q.Complete(first.ID); err != nil {
		t.Fatal(err)
	}
	second, ok, err := q.ClaimMedia(time.Hour)
	if err != nil || !ok || second.ID != "finalize_first" {
		t.Fatalf("wrong next: %+v %v", second, err)
	}
}

func TestDurableCancelDuringStartupAndRetryRules(t *testing.T) {
	dir := t.TempDir()
	q, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q.Enqueue(Job{ID: "a", Kind: Finalize})
	_, _ = q.Enqueue(Job{ID: "b", Kind: Transcode})
	if err := q.Requeue("b"); err == nil {
		t.Fatal("retrying pending job should not work")
	}
	if err := q.RequestCancel("b"); err != nil {
		t.Fatal(err)
	}
	if j, _ := q.Get("b"); j.State != Failed {
		t.Fatal("pending cancellation must complete immediately", j)
	}
	if err := q.Requeue("b"); err != nil {
		t.Fatal(err)
	}
	active, ok, err := q.Claim(Finalize, time.Hour)
	if !ok || err != nil {
		t.Fatal(err)
	}
	if err := q.RequestCancel(active.ID); err != nil {
		t.Fatal(err)
	}
	j, _ := q.Get(active.ID)
	if j.State != Cancelling {
		t.Fatal("active job must show stopping state", j)
	}
	if err := q.Complete(active.ID); err == nil {
		t.Fatal("cancelled job acknowledged as completed")
	}
	if err := q.Retry(active.ID, errors.New("failed"), 0, 1); err == nil {
		t.Fatal("cancelled job retried automatically")
	}
	q, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	j, _ = q.Get(active.ID)
	if j.State != Failed || j.LastError != "Остановлено пользователем" {
		t.Fatal("cancelled job restarted after crash", j)
	}
	if err := q.Requeue(active.ID); err != nil {
		t.Fatal(err)
	}
}
