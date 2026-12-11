package app

import (
	"context"
	"testing"
)

func TestEventSubReconnectURLNeverLeavesTwitch(t *testing.T) {
	for _, v := range []string{"wss://example.com/ws", "ws://eventsub.wss.twitch.tv/ws", "wss://eventsub.wss.twitch.tv.attacker.com/ws", "wss://eventsub.wss.twitch.tv:8443/ws"} {
		if validEventSubReconnectURL(v) {
			t.Fatalf("unsafe EventSub reconnect accepted: %q", v)
		}
	}
	if !validEventSubReconnectURL("wss://eventsub.wss.twitch.tv/ws?keepalive_timeout_seconds=10") {
		t.Fatal("valid Twitch reconnect rejected")
	}
}
func TestEventSubDisconnectClosesSocket(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	es.liveCancel = cancel
	if err := es.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("socket is still active after logout")
	}
}

func TestEventSubReconfigureCancelsOnlyActiveSocket(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	es.mu.Lock()
	es.liveCancel = cancel
	es.mu.Unlock()
	es.reconfigure()
	if ctx.Err() != context.Canceled {
		t.Fatal("subscription refresh should restart the current websocket")
	}
}
