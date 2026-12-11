package app

import (
	"testing"
	"time"
)

func TestEventSubConnectionStateTracksLiveSocketNotOAuth(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := es.Status().ConnectionState; got != "disconnected" {
		t.Fatalf("fresh status=%s", got)
	}
	es.mu.Lock()
	es.status = EventSubStatus{Connected: true, AuthState: "restored", ClientID: "client", LastValidated: time.Time{}}
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "connecting" {
		t.Fatalf("OAuth alone must not show connected, got %s", got)
	}
	es.mu.Lock()
	es.status.Active = true
	es.status.Subscribed = 1
	es.status.Expected = 2
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "partial" {
		t.Fatalf("partial=%s", got)
	}
	es.mu.Lock()
	es.status.Subscribed = 2
	es.status.LastConnected = time.Now()
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "active" {
		t.Fatalf("connected=%s", got)
	}
	es.mu.Lock()
	es.status.Active = false
	es.status.Subscribed = 0
	es.status.Error = "socket closed"
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "error" {
		t.Fatalf("socket error=%s", got)
	}
	es.mu.Lock()
	es.status.Error = ""
	es.status.WaitingChannels = true
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "waiting_channels" {
		t.Fatalf("no channels=%s", got)
	}
	es.mu.Lock()
	es.status.Pending = true
	es.mu.Unlock()
	if got := es.Status().ConnectionState; got != "authorizing" {
		t.Fatalf("authorizing=%s", got)
	}
}
