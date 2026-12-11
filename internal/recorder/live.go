package recorder

import (
	"context"
	"sync/atomic"
	"time"
)

// LiveConfig publishes the next-session configuration without restarting an
// active recording. The stored value is an immutable snapshot: callers must
// not modify it after Update, and must not mutate shared reference fields.
//
// Wake and Changes are separate coalescing notifications. A manual check can
// wake a polling worker without restarting a chat capture, whereas changing
// settings notifies both. Notifications never block a publisher.
type LiveConfig[T any] struct {
	value   atomic.Pointer[T]
	wake    chan struct{}
	changes chan struct{}
}

func NewLiveConfig[T any](initial T) *LiveConfig[T] {
	c := &LiveConfig[T]{wake: make(chan struct{}, 1), changes: make(chan struct{}, 1)}
	c.value.Store(&initial)
	return c
}

// Current returns the most recent published configuration snapshot.
func (c *LiveConfig[T]) Current() T {
	return *c.value.Load()
}

// Update publishes a complete replacement. In-flight recording sessions must
// continue to use their own captured source and settings.
func (c *LiveConfig[T]) Update(next T) {
	c.value.Store(&next)
	select {
	case c.changes <- struct{}{}:
	default:
	}
	c.Wake()
}

// Wake requests an immediate check without modifying configuration.
func (c *LiveConfig[T]) Wake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *LiveConfig[T]) Wakes() <-chan struct{}   { return c.wake }
func (c *LiveConfig[T]) Changes() <-chan struct{} { return c.changes }

// Wait returns false only when the worker is cancelled. A timeout or an
// explicit wake both permit the next scheduler iteration.
func (c *LiveConfig[T]) Wait(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-c.wake:
		return ctx.Err() == nil
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// WaitUntil is used for automatic cooldowns, which a user's "check now"
// action may interrupt. Past deadlines never delay the worker.
func (c *LiveConfig[T]) WaitUntil(ctx context.Context, until time.Time) bool {
	return c.Wait(ctx, time.Until(until))
}
