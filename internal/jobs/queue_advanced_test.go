package jobs

import (
	"testing"
	"time"
)

func TestPauseResumeSurvivesRestartAndCannotPauseRunning(t *testing.T) {
	root := t.TempDir()
	q, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"r1", "r2"} {
		if _, err := q.Enqueue(Job{ID: id, Kind: Repair, RecordID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.PausePending("r1"); err != nil {
		t.Fatal(err)
	}
	if err := q.PausePending("r1"); err == nil {
		t.Fatal("duplicate pause accepted")
	}
	q, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := q.Get("r1")
	if err != nil || paused.State != Paused || paused.Attempts != 0 {
		t.Fatalf("pause not durable: %+v %v", paused, err)
	}
	first, ok, err := q.ClaimMedia(time.Minute)
	if err != nil || !ok || first.ID != "r2" {
		t.Fatalf("paused task claimed: %+v %v %v", first, ok, err)
	}
	if err := q.PausePending("r2"); err == nil {
		t.Fatal("running task paused without stopping process")
	}
	if err := q.ResumePending("r1"); err != nil {
		t.Fatal(err)
	}
	second, ok, err := q.ClaimMedia(time.Minute)
	if err != nil || !ok || second.ID != "r1" {
		t.Fatalf("resume not scheduled: %+v %v %v", second, ok, err)
	}
	if err := q.ResumePending("r1"); err == nil {
		t.Fatal("running task resumed")
	}
}
func TestPauseDoesNotBypassExplicitCancel(t *testing.T) {
	q, _ := Open(t.TempDir())
	_, _ = q.Enqueue(Job{ID: "a", Kind: Verify, RecordID: "a"})
	if err := q.PausePending("a"); err != nil {
		t.Fatal(err)
	}
	if err := q.RequestCancel("a"); err != nil {
		t.Fatal(err)
	}
	j, _ := q.Get("a")
	if j.State != Failed {
		t.Fatal("cancel did not stop paused task", j.State)
	}
	if err := q.ResumePending("a"); err == nil {
		t.Fatal("cancelled task resumed")
	}
}
