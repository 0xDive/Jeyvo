package jobs

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRegistryCancellationBeforeAndAfterRegistration(t *testing.T) {
	r := NewRegistry()
	r.RequestCancel("before")
	ctx, cancel := context.WithCancel(context.Background())
	r.Register("before", cancel)
	if ctx.Err() == nil || !r.Unregister("before") {
		t.Fatal("cancellation before registration was lost")
	}
	second, stopSecond := context.WithCancel(context.Background())
	r.Register("after", stopSecond)
	r.RequestCancel("after")
	if second.Err() == nil || !r.Unregister("after") {
		t.Fatal("cancellation after registration was lost")
	}
	if r.Unregister("after") {
		t.Fatal("cancellation leaked across jobs")
	}
}

func TestRegistryConcurrentCancelAndRegister(t *testing.T) {
	for i := 0; i < 100; i++ {
		r := NewRegistry()
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); r.Register("same", cancel) }()
		go func() { defer wg.Done(); r.RequestCancel("same") }()
		wg.Wait()
		if ctx.Err() == nil || !r.Unregister("same") {
			t.Fatal("concurrent cancel lost")
		}
	}
}

func TestDispatcherClaimsMediaInPriorityOrder(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []Job{{ID: "low", Kind: Transcode, Priority: 1}, {ID: "high", Kind: Clip, Priority: 9}} {
		if _, err := q.Enqueue(j); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var order []string
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		err := (Dispatcher{Queue: q, PollInterval: time.Millisecond, Execute: func(_ context.Context, j Job) {
			order = append(order, j.ID)
			if e := q.Complete(j.ID); e != nil {
				t.Error(e)
			}
			if len(order) == 2 {
				cancel()
			}
		}}).Run(ctx)
		if err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("dispatcher did not finish")
	}
	if len(order) != 2 || order[0] != "high" || order[1] != "low" {
		t.Fatalf("unexpected order: %v", order)
	}
}

func TestDispatcherExitsWhenIdleAndContextCancelled(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		finished <- (Dispatcher{Queue: q, Execute: func(context.Context, Job) { t.Error("should not execute") }}).Run(ctx)
	}()
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not unblock idle dispatcher")
	}
}
