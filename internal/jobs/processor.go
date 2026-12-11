package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Outcome describes the durable result of executing a previously claimed job.
// Interrupted work is left running on disk so Open can recover its lease.
type Outcome uint8

const (
	OutcomeCompleted Outcome = iota
	OutcomeCancelled
	OutcomeFailed
	OutcomeInterrupted
	OutcomeTransitionError
)

// Result separates a handler failure from failure to persist its queue state.
// A job must not be reported as completed if the durable ACK failed.
type Result struct {
	Outcome       Outcome
	Err           error
	TransitionErr error
}

// RetryPolicy is evaluated after a handler fails, while the task is still
// claimed. The queue, not the policy, decides whether attempts are exhausted.
type RetryPolicy func(Job, error) (delay time.Duration, maxAttempts int)

// Processor owns the lifecycle of one claimed media job. The application owns
// the actual media handler and its user-facing diagnostics; this type owns
// context registration, durable cancellation, retries and completion ACKs.
// Only the single Dispatcher should call Process in normal operation.
type Processor struct {
	Queue      *Queue
	Registry   *Registry
	Execute    func(context.Context, Job) error
	Retry      RetryPolicy
	OnFinished func(Job)
}

// Process requires a job already claimed by Queue. The context must be the
// dispatcher/root context; manual cancellation uses Registry and Queue.
func (p Processor) Process(ctx context.Context, job Job) Result {
	if p.Queue == nil || p.Registry == nil || p.Execute == nil {
		return Result{Outcome: OutcomeTransitionError, TransitionErr: errors.New("jobs: processor requires queue, registry and handler")}
	}

	jobCtx, cancel := context.WithCancel(ctx)
	p.Registry.Register(job.ID, cancel)
	// RequestCancel is persisted before the caller signals the worker. A
	// cancellation between Claim and Register must also reach the handler.
	current, getErr := p.Queue.Get(job.ID)
	if getErr == nil {
		switch current.State {
		case Cancelling:
			p.Registry.RequestCancel(job.ID)
		case Running:
			// This claimed task is ready to execute.
		default:
			getErr = fmt.Errorf("jobs: task %s is not claimed (state %s)", job.ID, current.State)
		}
	}
	var runErr error
	switch {
	case getErr != nil:
		runErr = getErr
	case jobCtx.Err() != nil:
		runErr = jobCtx.Err()
	default:
		runErr = p.Execute(jobCtx, job)
	}
	manualCancel := p.Registry.Unregister(job.ID)
	cancel()
	if p.OnFinished != nil {
		p.OnFinished(job)
	}
	if getErr != nil {
		return Result{Outcome: OutcomeTransitionError, Err: runErr, TransitionErr: getErr}
	}

	// The state on disk is authoritative even when a cancellation request
	// raced with unregistration of the in-memory cancellation callback.
	current, getErr = p.Queue.Get(job.ID)
	if getErr != nil {
		return Result{Outcome: OutcomeTransitionError, Err: runErr, TransitionErr: getErr}
	}
	if manualCancel || current.State == Cancelling {
		if err := p.Queue.Cancel(job.ID); err != nil {
			return Result{Outcome: OutcomeTransitionError, Err: runErr, TransitionErr: err}
		}
		return Result{Outcome: OutcomeCancelled, Err: runErr}
	}
	if ctx.Err() != nil {
		// A process shutdown is not a user cancellation. The lease will be
		// recovered from Running when the queue is opened on restart.
		return Result{Outcome: OutcomeInterrupted, Err: ctx.Err()}
	}
	if runErr != nil {
		var delay time.Duration
		var maxAttempts int
		if p.Retry != nil {
			delay, maxAttempts = p.Retry(job, runErr)
		} else {
			maxAttempts = job.Attempts // opt-in retry only, no implicit loop
		}
		if err := p.Queue.Retry(job.ID, runErr, delay, maxAttempts); err != nil {
			return p.recoverLateCancel(job, runErr, err)
		}
		return Result{Outcome: OutcomeFailed, Err: runErr}
	}
	if err := p.Queue.Complete(job.ID); err != nil {
		return p.recoverLateCancel(job, nil, err)
	}
	return Result{Outcome: OutcomeCompleted}
}

// A cancellation may become durable after Process checks the queue state but
// just before its ACK. Resolve that late Cancelling state instead of leaving a
// task stuck until restart. Other persistence failures are surfaced unchanged.
func (p Processor) recoverLateCancel(job Job, runErr, transitionErr error) Result {
	current, err := p.Queue.Get(job.ID)
	if err == nil && current.State == Cancelling {
		if cancelErr := p.Queue.Cancel(job.ID); cancelErr == nil {
			return Result{Outcome: OutcomeCancelled, Err: runErr}
		} else {
			transitionErr = errors.Join(transitionErr, cancelErr)
		}
	}
	return Result{Outcome: OutcomeTransitionError, Err: runErr, TransitionErr: transitionErr}
}
