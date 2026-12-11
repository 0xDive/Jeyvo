package recorder

import (
	"sync"
	"testing"
	"time"
)

func TestGatePriorityFIFOAndRelease(t *testing.T) {
	priorities := map[string]int{"busy": 0, "earlier": 2, "later": 2, "urgent": 9}
	g := NewGate(func(s string) int { return priorities[s] })
	if ok, _ := g.TryAcquire("busy", 1); !ok {
		t.Fatal("initial slot was not granted")
	}
	for _, name := range []string{"earlier", "later", "urgent"} {
		if ok, _ := g.TryAcquire(name, 1); ok {
			t.Fatal("capacity limit violated", name)
		}
	}
	g.Release("busy")
	if ok, _ := g.TryAcquire("earlier", 1); ok {
		t.Fatal("lower-priority worker overtook urgent worker")
	}
	if ok, _ := g.TryAcquire("urgent", 1); !ok {
		t.Fatal("highest priority worker should win")
	}
	g.Release("urgent")
	if ok, _ := g.TryAcquire("later", 1); ok {
		t.Fatal("newer equal-priority worker overtook earlier worker")
	}
	if ok, _ := g.TryAcquire("earlier", 1); !ok {
		t.Fatal("FIFO slot should be granted")
	}
	g.Release("earlier")
	if ok, _ := g.TryAcquire("later", 1); !ok {
		t.Fatal("remaining worker did not get slot")
	}
	g.Release("later")
	if a, q := g.Counts(); a != 0 || q != 0 {
		t.Fatalf("slots leaked: active=%d, queued=%d", a, q)
	}
}

func TestGateWakesWaiterAndDoesNotLeak(t *testing.T) {
	g := NewGate(func(int) int { return 0 })
	if ok, _ := g.TryAcquire(1, 1); !ok {
		t.Fatal("slot not granted")
	}
	if ok, changed := g.TryAcquire(2, 1); ok {
		t.Fatal("second worker admitted")
	} else {
		g.Release(1)
		select {
		case <-changed:
		case <-time.After(time.Second):
			t.Fatal("no wakeup")
		}
	}
	if ok, _ := g.TryAcquire(2, 1); !ok {
		t.Fatal("no handoff")
	}
	g.Release(2)
	g.Release(2)
}

func TestGateConcurrency(t *testing.T) {
	g := NewGate(func(int) int { return 0 })
	var wg sync.WaitGroup
	for n := 0; n < 40; n++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for attempts := 0; attempts < 200; attempts++ {
				if ok, _ := g.TryAcquire(i, 0); !ok {
					t.Error("unlimited capacity rejected worker")
					return
				}
				if !g.Contains(i) {
					t.Error("active worker missing")
				}
				g.Release(i)
			}
		}(n)
	}
	wg.Wait()
	if a, q := g.Counts(); a != 0 || q != 0 {
		t.Fatalf("leaked slots %d/%d", a, q)
	}
}
