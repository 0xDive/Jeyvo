package jobs

import (
	"context"
	"sync"
)

// Registry associates running jobs with their cancellation functions.
// Cancellation requests are remembered even if they arrive before registration
// (the queue separately persists the requested state across restarts).
type Registry struct {
	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	requested map[string]bool
}

func NewRegistry() *Registry {
	return &Registry{
		cancels:   make(map[string]context.CancelFunc),
		requested: make(map[string]bool),
	}
}

// Register is safe to call after RequestCancel: the new worker is cancelled
// immediately, without missing the request between Claim and registration.
func (r *Registry) Register(id string, cancel context.CancelFunc) {
	r.mu.Lock()
	r.cancels[id] = cancel
	requested := r.requested[id]
	r.mu.Unlock()
	if requested {
		cancel()
	}
}

func (r *Registry) RequestCancel(id string) {
	r.mu.Lock()
	r.requested[id] = true
	cancel := r.cancels[id]
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Unregister clears the live cancellation state and reports whether the user
// requested cancellation. The durable job state is owned by Queue.
func (r *Registry) Unregister(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cancels, id)
	requested := r.requested[id]
	delete(r.requested, id)
	return requested
}
