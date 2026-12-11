package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A saved OAuth token or stale event does not prove a live EventSub websocket.
func TestEventSubLiveness(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	es.mu.Lock()
	es.status = EventSubStatus{Connected: true, Active: true, Subscribed: 3, Expected: 4, LastConnected: now.Add(-time.Minute), LastHeartbeat: now}
	es.mu.Unlock()
	current := es.Status()
	if current.ConnectionState != "partial" {
		t.Fatalf("missing subscription hidden as active: %+v", current)
	}
	if current.LastHeartbeat != now {
		t.Fatalf("heartbeat missing: %+v", current)
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"last_heartbeat"`) {
		t.Fatalf("heartbeat not surfaced to UI: %s", encoded)
	}
	es.mu.Lock()
	es.status.Subscribed = 4
	es.mu.Unlock()
	if es.Status().ConnectionState != "active" {
		t.Fatal("all subscriptions should be active")
	}
}
