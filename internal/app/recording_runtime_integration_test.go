package app

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// A worker can finish after a channel has been edited or restarted. Its
// callbacks must not overwrite the replacement worker's live status.
func TestReplacedWorkerCannotOverwriteLiveRuntime(t *testing.T) {
	current := &worker{channel: Channel{ID: "channel"}}
	stale := &worker{channel: Channel{ID: "channel"}}
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	m := &Manager{
		workers:  map[string]*worker{"channel": current},
		runtimes: map[string]Runtime{"channel": {State: "recording", RecordingID: "current", Bytes: 8192, LastSegmentAt: &now}},
	}
	want := m.runtimes["channel"]
	m.beginCapture(stale, "old")
	m.setStatus(stale, "error", "not current", 1, nil)
	m.captureProgress(stale, 10240, 5)
	m.probeFailure(stale, errors.New("not current"))
	m.captureFailure(stale, errors.New("not current"))
	m.captureRecoveryCounts(stale, 4, 3)
	m.scheduleReconnect(stale, time.Minute, 2)
	m.clearReconnectWait(stale)
	m.setCooldownUntil(stale, time.Now().Add(time.Minute))
	if got := m.runtimes["channel"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("stale worker replaced the current status: got %+v; want %+v", got, want)
	}
	m.beginCapture(current, "new")
	if got := m.runtimes["channel"]; got.RecordingID != "new" || got.Bytes != 0 {
		t.Fatalf("current worker failed to publish new recording: %+v", got)
	}
}

func TestRuntimeSnapshotDoesNotMutateWorkerMetrics(t *testing.T) {
	stale := time.Now().Add(-time.Minute)
	m := &Manager{runtimes: map[string]Runtime{
		"channel": {State: "recording", SpeedBps: 1700, LastSegmentAt: &stale},
	}}
	first := m.statuses()
	if first["channel"].SpeedBps != 0 {
		t.Fatalf("stale monitoring speed not suppressed: %+v", first["channel"])
	}
	if m.runtimes["channel"].SpeedBps != 1700 {
		t.Fatal("monitoring modified the stored worker runtime")
	}
	fresh := stale.Add(time.Second)
	first["channel"] = Runtime{State: "error", LastSegmentAt: &fresh}
	if m.runtimes["channel"].State != "recording" {
		t.Fatal("mutating the response map changed the manager")
	}
}
