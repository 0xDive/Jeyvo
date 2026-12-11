package jobs

import (
	"errors"
	"testing"
	"time"
)

func TestResolvedFailuresPersistAndAreReopenedOnRetry(t *testing.T) {
	root := t.TempDir()
	q, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"failed1", "failed2"} {
		if _, err := q.Enqueue(Job{ID: id, RecordID: "record1", Kind: Verify}); err != nil {
			t.Fatal(err)
		}
		job, ok, err := q.Claim(Verify, time.Minute)
		if err != nil || !ok {
			t.Fatalf("claim: %v", err)
		}
		if err := q.Retry(job.ID, errors.New("invalid PTS"), 0, job.Attempts); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := q.ResolveRecordFailures("record1", "manual"); err != nil || n != 2 {
		t.Fatalf("resolve: %d %v", n, err)
	}
	if n, err := q.ResolveRecordFailures("record1", "manual"); err != nil || n != 0 {
		t.Fatalf("not idempotent: %d %v", n, err)
	}
	q, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"failed1", "failed2"} {
		j, e := q.Get(id)
		if e != nil || j.State != Failed || j.LastError == "" || j.ResolvedAt.IsZero() || j.ResolvedReason != "manual" {
			t.Fatalf("audit trail lost: %+v, %v", j, e)
		}
	}
	if err := q.Requeue("failed1"); err != nil {
		t.Fatal(err)
	}
	again, err := q.Get("failed1")
	if err != nil || again.State != Pending || !again.ResolvedAt.IsZero() || again.ResolvedReason != "" {
		t.Fatalf("retry not reopened: %+v, %v", again, err)
	}
}

func TestOnlySelectedKindsResolveAfterSuccessfulRepair(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []Kind{Verify, Transcode} {
		id := string(kind)
		if _, err = q.Enqueue(Job{ID: id, Kind: kind, RecordID: "r1"}); err != nil {
			t.Fatal(err)
		}
		var j Job
		var ok bool
		if kind == Verify {
			j, ok, err = q.Claim(Verify, time.Minute)
		} else {
			j, ok, err = q.ClaimMedia(time.Minute)
		}
		if err != nil || !ok {
			t.Fatalf("claim %s: %v", kind, err)
		}
		if err = q.Retry(id, errors.New("broken"), 0, j.Attempts); err != nil {
			t.Fatal(err)
		}
	}
	n, err := q.ResolveRecordFailures("r1", "repaired", Verify, Repair, Finalize)
	if err != nil || n != 1 {
		t.Fatalf("wrong auto resolution: %d %v", n, err)
	}
	v, _ := q.Get("verify")
	tr, _ := q.Get("transcode")
	if v.ResolvedAt.IsZero() || !tr.ResolvedAt.IsZero() {
		t.Fatalf("wrong affected job: %v %v", v, tr)
	}
	if err := q.ResolveFailure("transcode"); err != nil {
		t.Fatal(err)
	}
	tr, _ = q.Get("transcode")
	if tr.ResolvedAt.IsZero() {
		t.Fatal("single-operation resolution missing")
	}
	if _, err := q.ResolveRecordFailures("bad/id", "manual"); err == nil {
		t.Fatal("unsafe record ID was accepted")
	}
}
