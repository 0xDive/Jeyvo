package recorder

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestLiveConfigKeepsChangesDistinctFromManualWake(t *testing.T) {
	c := NewLiveConfig("initial")
	if c.Current() != "initial" {
		t.Fatal("initial state lost")
	}
	c.Wake()
	select {
	case <-c.Changes():
		t.Fatal("manual check should not restart chat")
	default:
	}
	if !c.Wait(context.Background(), time.Second) {
		t.Fatal("manual wake should resume polling")
	}
	c.Update("next")
	if c.Current() != "next" {
		t.Fatal("new state was not published")
	}
	select {
	case <-c.Changes():
	default:
		t.Fatal("config update must notify chat")
	}
	select {
	case <-c.Wakes():
	default:
		t.Fatal("config update must notify polling")
	}
}

func TestLiveConfigCoalescesManyConcurrentUpdates(t *testing.T) {
	c := NewLiveConfig(0)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(value int) { defer wg.Done(); c.Update(value) }(i)
	}
	wg.Wait()
	if n := c.Current(); n < 0 || n >= 100 {
		t.Fatalf("unexpected published value %d", n)
	}
	select {
	case <-c.Wakes():
	default:
		t.Fatal("wake lost after concurrent updates")
	}
	select {
	case <-c.Changes():
	default:
		t.Fatal("change notification lost")
	}
	select {
	case <-c.Wakes():
		t.Fatal("multiple updates should not pile up wake signals")
	default:
	}
}

func TestLiveConfigWaitCancellationAndDeadlines(t *testing.T) {
	c := NewLiveConfig(0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c.Wait(ctx, time.Hour) || c.WaitUntil(ctx, time.Now().Add(time.Hour)) {
		t.Fatal("cancelled worker resumed")
	}
	if !c.WaitUntil(context.Background(), time.Now().Add(-time.Second)) {
		t.Fatal("past deadline should be immediate")
	}
}
