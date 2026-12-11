package jobs

import (
	"context"
	"errors"
	"time"
)

// Dispatcher is the single consumer of all CPU/disk-intensive jobs. A job is
// claimed only immediately before Execute, preventing phantom Running states.
// Task kind handlers and application-specific error policies remain outside
// the queue and its scheduler.
type Dispatcher struct {
	Queue         *Queue
	Execute       func(context.Context, Job)
	OnError       func(error)
	Lease         time.Duration
	PollInterval  time.Duration
	ErrorInterval time.Duration
}

func (d Dispatcher) Run(ctx context.Context) error {
	if d.Queue == nil || d.Execute == nil {
		return errors.New("jobs: dispatcher requires queue and execute callback")
	}
	lease, idle, failure := d.Lease, d.PollInterval, d.ErrorInterval
	if lease <= 0 {
		lease = 24 * time.Hour
	}
	if idle <= 0 {
		idle = 200 * time.Millisecond
	}
	if failure <= 0 {
		failure = time.Second
	}
	for ctx.Err() == nil {
		job, ok, err := d.Queue.ClaimMedia(lease)
		if err != nil {
			if d.OnError != nil {
				d.OnError(err)
			}
			if !wait(ctx, failure) {
				return nil
			}
			continue
		}
		if !ok {
			if !wait(ctx, idle) {
				return nil
			}
			continue
		}
		d.Execute(ctx, job)
	}
	return nil
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
