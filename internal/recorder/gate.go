package recorder

import "sync"

// Gate limits active recording sessions, not stream probes or media processing.
// Key is the identity of a worker instance, rather than a channel identifier:
// an old worker may still be exiting when its replacement starts.
//
// Priority is sampled when a slot becomes available; ties use arrival order.
// All operations are safe for concurrent use.
type Gate[Key comparable] struct {
	mu       sync.Mutex
	active   map[Key]struct{}
	waiting  map[Key]uint64
	next     uint64
	changed  chan struct{}
	priority func(Key) int
}

func NewGate[Key comparable](priority func(Key) int) *Gate[Key] {
	if priority == nil {
		panic("recorder: nil priority function")
	}
	return &Gate[Key]{active: make(map[Key]struct{}), waiting: make(map[Key]uint64), changed: make(chan struct{}), priority: priority}
}

func (g *Gate[Key]) signalLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// Signal wakes waiting workers to re-evaluate their priority or schedule.
func (g *Gate[Key]) Signal() {
	g.mu.Lock()
	g.signalLocked()
	g.mu.Unlock()
}

// TryAcquire registers a waiting worker, and grants a slot when the limit and
// its current priority permit. A maximum of zero means unlimited capacity.
// The returned channel is closed whenever admission conditions may change.
func (g *Gate[Key]) TryAcquire(key Key, maximum int) (bool, <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, active := g.active[key]; active {
		return true, g.changed
	}
	if _, queued := g.waiting[key]; !queued {
		g.next++
		g.waiting[key] = g.next
	}
	if maximum == 0 || len(g.active) < maximum {
		best := key
		bestPriority, bestOrder := g.priority(key), g.waiting[key]
		for other, order := range g.waiting {
			priority := g.priority(other)
			if priority > bestPriority || (priority == bestPriority && order < bestOrder) {
				best, bestPriority, bestOrder = other, priority, order
			}
		}
		if best == key {
			delete(g.waiting, key)
			g.active[key] = struct{}{}
			g.signalLocked()
			return true, g.changed
		}
	}
	return false, g.changed
}

// Release is idempotent; it removes the worker from both active and waiting.
func (g *Gate[Key]) Release(key Key) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.active[key]; ok {
		delete(g.active, key)
		g.signalLocked()
	}
	if _, ok := g.waiting[key]; ok {
		delete(g.waiting, key)
		g.signalLocked()
	}
}

func (g *Gate[Key]) Counts() (active, queued int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.active), len(g.waiting)
}

// Active provides a concurrency-safe snapshot, e.g. for diagnostics.
func (g *Gate[Key]) Active() []Key {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]Key, 0, len(g.active))
	for key := range g.active {
		keys = append(keys, key)
	}
	return keys
}

func (g *Gate[Key]) Contains(key Key) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.active[key]
	return ok
}
