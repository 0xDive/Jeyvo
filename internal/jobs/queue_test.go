package jobs

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestDurableEnqueueAndRestart(t *testing.T) {
	dir := t.TempDir()
	q, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: "finish_rec-1", Kind: Finalize, RecordID: "rec-1", Body: `{"container":"mp4"}`}
	inserted, err := q.Enqueue(job)
	if err != nil || !inserted {
		t.Fatalf("initial enqueue: %v, %v", inserted, err)
	}
	if inserted, err = q.Enqueue(job); err != nil || inserted {
		t.Fatalf("must be idempotent: %v %v", inserted, err)
	}
	q, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := q.Claim(Finalize, time.Second)
	if err != nil || !ok || got.ID != job.ID || got.Attempts != 1 {
		t.Fatalf("claim: %+v %v %v", got, ok, err)
	}
	if err := q.Complete(job.ID); err != nil {
		t.Fatal(err)
	}
	q, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, ok, err = q.Claim(Finalize, time.Second)
	if err != nil || ok {
		t.Fatalf("completed task executed again: %v %v", ok, err)
	}
}

func TestRestartReclaimsInFlightJob(t *testing.T) {
	dir := t.TempDir()
	q, _ := Open(dir)
	_, _ = q.Enqueue(Job{ID: "finish_one", Kind: Finalize, RecordID: "one"})
	_, ok, err := q.Claim(Finalize, time.Hour)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	// A restarted process must recover even an unexpired lease: only one
	// instance may own the queue directory at a time.
	q2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := q2.Claim(Finalize, time.Minute)
	if err != nil || !ok || j.Attempts != 2 {
		t.Fatalf("resume: %+v %v %v", j, ok, err)
	}
}

func TestRetriesAreDurableAndManuallyRecoverable(t *testing.T) {
	dir := t.TempDir()
	q, _ := Open(dir)
	_, _ = q.Enqueue(Job{ID: "notify_one", Kind: Notify, RecordID: "one", Body: "message"})
	_, ok, err := q.Claim(Notify, time.Minute)
	if !ok || err != nil {
		t.Fatal(err)
	}
	if err := q.Retry("notify_one", errors.New("temporary timeout"), time.Hour, 2); err != nil {
		t.Fatal(err)
	}
	q, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ = q.Claim(Notify, time.Minute); ok {
		t.Fatal("retried before due time")
	}
	if err := q.Requeue("notify_one"); err != nil {
		t.Fatal(err)
	}
	_, ok, err = q.Claim(Notify, time.Minute)
	if !ok || err != nil {
		t.Fatal(err)
	}
	if err := q.Retry("notify_one", errors.New("second failure"), time.Hour, 2); err != nil {
		t.Fatal(err)
	}
	j, err := q.Get("notify_one")
	if err != nil || j.State != Failed {
		t.Fatalf("expected failed job: %+v %v", j, err)
	}
	if err := q.Requeue("notify_one"); err != nil {
		t.Fatal(err)
	}
	j, ok, err = q.Claim(Notify, time.Minute)
	if err != nil || !ok || j.Attempts != 3 {
		t.Fatalf("retry after manual requeue: %+v %v", j, err)
	}
}

func TestConcurrentClaimDoesNotDuplicateJobs(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q.Enqueue(Job{ID: "finish_r", Kind: Finalize})
	var wg sync.WaitGroup
	claimed := make(chan bool, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, e := q.Claim(Finalize, time.Minute)
			if e != nil {
				t.Error(e)
			}
			claimed <- ok
		}()
	}
	wg.Wait()
	close(claimed)
	count := 0
	for c := range claimed {
		if c {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("multiple workers claimed same task: %d", count)
	}
}

func TestQueueRejectsTamperingAndBadIdentifiers(t *testing.T) {
	q, _ := Open(t.TempDir())
	if _, err := q.Enqueue(Job{ID: "../outside", Kind: Finalize}); err == nil {
		t.Fatal("path traversal accepted")
	}
	if _, err := q.Enqueue(Job{ID: "ok", Kind: "unknown"}); err == nil {
		t.Fatal("invalid job type")
	}
}

func TestNotificationsPreserveOrderAcrossBackoff(t *testing.T) {
	q, _ := Open(t.TempDir())
	_, _ = q.Enqueue(Job{ID: "notify_start", Kind: Notify, RecordID: "x"})
	_, _, _ = q.Claim(Notify, time.Minute)
	if err := q.Retry("notify_start", errors.New("telegram offline"), time.Hour, 0); err != nil {
		t.Fatal(err)
	}
	_, _ = q.Enqueue(Job{ID: "notify_end", Kind: Notify, RecordID: "x"})
	// Do not report "recording complete" before the delayed start message.
	if job, ok, _ := q.Claim(Notify, time.Minute); ok {
		t.Fatalf("out-of-order notification: %+v", job)
	}
}

func TestFinalizationPriorityPersistsAndCancellation(t *testing.T) {
	dir := t.TempDir()
	q, _ := Open(dir)
	_, _ = q.Enqueue(Job{ID: "finish_low", Kind: Finalize, RecordID: "low"})
	_, _ = q.Enqueue(Job{ID: "finish_high", Kind: Finalize, RecordID: "high"})
	if err := q.SetPriority("finish_high", 5); err != nil {
		t.Fatal(err)
	}
	q, _ = Open(dir)
	j, ok, err := q.Claim(Finalize, time.Minute)
	if err != nil || !ok || j.ID != "finish_high" {
		t.Fatalf("priority lost: %+v %v", j, err)
	}
	if err := q.Cancel("finish_low"); err != nil {
		t.Fatal(err)
	}
	saved, _ := q.Get("finish_low")
	if saved.State != Failed {
		t.Fatal("cancel not persisted", saved)
	}
	if _, ok, _ := q.Claim(Finalize, time.Minute); ok {
		t.Fatal("cancelled job was claimed")
	}
	if err := q.Requeue("finish_low"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := q.Claim(Finalize, time.Minute); !ok {
		t.Fatal("manual retry failed")
	}
	if err := q.SetPriority("finish_high", 3); err == nil {
		t.Fatal("priority altered on running job")
	}
}

func TestTranscodeQueuePriorityCancellationAndRestart(t *testing.T) {
	dir := t.TempDir()
	q, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"transcode_low", "transcode_high"} {
		if _, err := q.Enqueue(Job{ID: id, Kind: Transcode, RecordID: id, Body: `{"encoder":"libx265"}`}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.SetPriority("transcode_high", 8); err != nil {
		t.Fatal(err)
	}
	first, ok, err := q.Claim(Transcode, time.Hour)
	if err != nil || !ok || first.ID != "transcode_high" {
		t.Fatalf("priority ignored: %+v %v %v", first, ok, err)
	}
	q, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	recovered, ok, err := q.Claim(Transcode, time.Hour)
	if err != nil || !ok || recovered.ID != "transcode_high" || recovered.Attempts != 2 {
		t.Fatalf("restart not recoverable: %+v %v %v", recovered, ok, err)
	}
	if err := q.Cancel(recovered.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.Requeue(recovered.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Get(recovered.ID); err != nil {
		t.Fatal(err)
	}
}

func TestMediaRankRespectsUserPriority(t *testing.T) {
	earlier := Job{Kind: Transcode, CreatedAt: time.Unix(1, 0)}
	for _, k := range []Kind{Repair, ImportVOD, Finalize} {
		later := Job{Kind: k, CreatedAt: earlier.CreatedAt.Add(time.Minute)}
		if !mediaLess(later, earlier) || mediaLess(earlier, later) {
			t.Fatalf("wrong rank for %v", k)
		}
		earlier.Priority++
		if mediaLess(later, earlier) || !mediaLess(earlier, later) {
			t.Fatal("ignored user priority")
		}
		earlier = later
	}
}
