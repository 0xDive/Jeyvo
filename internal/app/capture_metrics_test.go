package app

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestCaptureMetricsDoNotRetainReconnectSpeedOrResolvedError(t *testing.T) {
	st, e := newStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	w := &worker{channel: Channel{ID: "test"}}
	m.workers["test"] = w
	now := time.Now().Add(-time.Second)
	m.runtimes["test"] = Runtime{State: "reconnecting", Bytes: 100, SpeedBps: 5000, LastCheck: &now, LastError: "temporary CDN error", ErrorCode: "network"}
	m.setStatus(w, "recording", "active", 200, nil)
	if m.runtimes["test"].SpeedBps != 0 {
		t.Fatal("reused speed from stalled connection")
	}
	m.captureProgress(w, 300, 0)
	r := m.runtimes["test"]
	if r.LastSegmentAt == nil || r.LastError != "" || r.ErrorCode != "" {
		t.Fatalf("resolved capture error remains active: %+v", r)
	}
	last := time.Now().Add(-time.Second)
	r.LastCheck = &last
	m.runtimes["test"] = r
	m.setStatus(w, "recording", "active", 600, nil)
	if m.runtimes["test"].SpeedBps <= 0 {
		t.Fatalf("normal bitrate not reported: %+v", m.runtimes["test"])
	}
	m.setStatus(w, "reconnecting", "waiting", 600, nil)
	if m.runtimes["test"].SpeedBps != 0 {
		t.Fatal("rate not cleared on reconnect")
	}
}
