package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func claimedProcessingJob(t *testing.T, kind Kind) (*Queue, Job) {
	t.Helper()
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(Job{ID: "process_1", Kind: kind, RecordID: "record_1"}); err != nil {
		t.Fatal(err)
	}
	job, ok, err := q.ClaimMedia(time.Hour)
	if err != nil || !ok {
		t.Fatalf("claim: %v, %v", err, ok)
	}
	return q, job
}

func TestProcessorCompletesOnlyAfterDurableAck(t *testing.T) {
	q, job := claimedProcessingJob(t, Transcode)
	r := NewRegistry()
	entered := make(chan struct{})
	release := make(chan struct{})
	ended := make(chan Result, 1)
	var cleaned int
	go func() {
		ended <- (Processor{
			Queue: q, Registry: r,
			Execute:    func(context.Context, Job) error { close(entered); <-release; return nil },
			OnFinished: func(Job) { cleaned++ },
		}).Process(context.Background(), job)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never started")
	}
	if got, err := q.Get(job.ID); err != nil || got.State != Running {
		t.Fatalf("acknowledged before handler exit: %+v %v", got, err)
	}
	close(release)
	select {
	case result := <-ended:
		if result.Outcome != OutcomeCompleted || result.Err != nil || result.TransitionErr != nil {
			t.Fatalf("result: %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not finish")
	}
	if got, err := q.Get(job.ID); err != nil || got.State != Done || cleaned != 1 {
		t.Fatalf("missing durable ACK or cleanup: %+v %v %d", got, err, cleaned)
	}
}

func TestProcessorCancellationPersistedBeforeRegistration(t *testing.T) {
	for _, kind := range []Kind{Finalize, Transcode, QualityMap, Clip} {
		t.Run(string(kind), func(t *testing.T) {
			q, job := claimedProcessingJob(t, kind)
			if err := q.RequestCancel(job.ID); err != nil {
				t.Fatal(err)
			}
			called := false
			res := (Processor{Queue: q, Registry: NewRegistry(), Execute: func(context.Context, Job) error {
				called = true
				return nil
			}}).Process(context.Background(), job)
			if called || res.Outcome != OutcomeCancelled {
				t.Fatalf("cancel ignored: %+v handler=%v", res, called)
			}
			if got, _ := q.Get(job.ID); got.State != Failed || got.LastError != "Остановлено пользователем" {
				t.Fatalf("cancel not durable: %+v", got)
			}
		})
	}
}

func TestProcessorCancellationDuringExecution(t *testing.T) {
	q, job := claimedProcessingJob(t, Finalize)
	r := NewRegistry()
	started := make(chan struct{})
	finished := make(chan Result, 1)
	go func() {
		finished <- (Processor{Queue: q, Registry: r, Execute: func(ctx context.Context, _ Job) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}}).Process(context.Background(), job)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never started")
	}
	if err := q.RequestCancel(job.ID); err != nil {
		t.Fatal(err)
	}
	r.RequestCancel(job.ID)
	select {
	case result := <-finished:
		if result.Outcome != OutcomeCancelled {
			t.Fatalf("wrong terminal result: %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation failed to stop handler")
	}
	if got, _ := q.Get(job.ID); got.State != Failed {
		t.Fatalf("cancel not persisted: %+v", got)
	}
}

func TestProcessorShutdownIsRecoveredOnRestart(t *testing.T) {
	q, job := claimedProcessingJob(t, Repair)
	ctx, stop := context.WithCancel(context.Background())
	finished := make(chan Result, 1)
	entered := make(chan struct{})
	go func() {
		finished <- (Processor{Queue: q, Registry: NewRegistry(), Execute: func(ctx context.Context, _ Job) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}}).Process(ctx, job)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler not started")
	}
	stop()
	select {
	case result := <-finished:
		if result.Outcome != OutcomeInterrupted {
			t.Fatalf("shutdown counted as a failed job: %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown not observed")
	}
	if got, _ := q.Get(job.ID); got.State != Running {
		t.Fatalf("shutdown prematurely ACKed: %+v", got)
	}
	reopened, err := Open(filepath.Dir(q.dir))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := reopened.Get(job.ID); got.State != Pending {
		t.Fatalf("unrecovered lease: %+v", got)
	}
}

func TestProcessorFailureRetryAndTerminalFailure(t *testing.T) {
	for _, maxAttempts := range []int{1, 3} {
		q, job := claimedProcessingJob(t, Finalize)
		failure := errors.New("media processing failed")
		res := (Processor{
			Queue: q, Registry: NewRegistry(),
			Execute: func(context.Context, Job) error { return failure },
			Retry:   func(Job, error) (time.Duration, int) { return time.Minute, maxAttempts },
		}).Process(context.Background(), job)
		if res.Outcome != OutcomeFailed || !errors.Is(res.Err, failure) {
			t.Fatalf("error lost: %+v", res)
		}
		state, _ := q.Get(job.ID)
		if maxAttempts == 1 && state.State != Failed {
			t.Fatalf("terminal failure retried: %+v", state)
		}
		if maxAttempts == 3 && (state.State != Pending || !state.Due.After(time.Now())) {
			t.Fatalf("retry delay lost: %+v", state)
		}
	}
}

func TestProcessorConcurrentCancelAndRegister(t *testing.T) {
	for i := 0; i < 30; i++ {
		q, job := claimedProcessingJob(t, Transcode)
		r := NewRegistry()
		goSignal := make(chan struct{})
		results := make(chan Result, 1)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-goSignal
			if err := q.RequestCancel(job.ID); err == nil {
				r.RequestCancel(job.ID)
			}
		}()
		go func() {
			results <- (Processor{Queue: q, Registry: r, Execute: func(ctx context.Context, _ Job) error {
				<-ctx.Done()
				return ctx.Err()
			}}).Process(context.Background(), job)
		}()
		close(goSignal)
		select {
		case res := <-results:
			if res.Outcome != OutcomeCancelled {
				t.Fatalf("lost cancel: %+v", res)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent cancel hung")
		}
		wg.Wait()
	}
}

func TestProcessorRejectsUnclaimedJob(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: "not_claimed", Kind: Transcode}
	if _, err := q.Enqueue(job); err != nil {
		t.Fatal(err)
	}
	called := false
	res := (Processor{Queue: q, Registry: NewRegistry(), Execute: func(context.Context, Job) error {
		called = true
		return nil
	}}).Process(context.Background(), job)
	if res.Outcome != OutcomeTransitionError || called {
		t.Fatalf("ran unclaimed task: %+v", res)
	}
	if got, _ := q.Get(job.ID); got.State != Pending {
		t.Fatalf("unclaimed task changed: %+v", got)
	}
}
