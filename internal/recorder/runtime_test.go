package recorder

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestRuntimeTransitionBitrateAndStateChange(t *testing.T) {
	now := time.Date(2026, time.November, 9, 13, 0, 0, 0, time.UTC)
	previous := now.Add(-2 * time.Second)
	r := Runtime{State: "recording", Bytes: 100, SpeedBps: 70, LastCheck: &previous}
	r.Transition("recording", "still recording", 600, nil, now)
	if r.SpeedBps != 250 || r.Bytes != 600 || r.State != "recording" || r.Detail != "still recording" {
		t.Fatalf("unexpected advancing recording: %+v", r)
	}
	if r.LastCheck == nil || !r.LastCheck.Equal(now) {
		t.Fatalf("last sample not updated: %+v", r)
	}
	// Rapid status updates lack a trustworthy interval; retain the last
	// calculated rate as the previous implementation did.
	r.Transition("recording", "still recording", 650, nil, now.Add(50*time.Millisecond))
	if r.SpeedBps != 250 {
		t.Fatalf("short sampling interval changed speed: %+v", r)
	}
	r.Transition("reconnecting", "network stalled", 650, nil, now.Add(time.Second))
	if r.SpeedBps != 0 {
		t.Fatalf("stale rate survived reconnect: %+v", r)
	}
	r.Transition("recording", "recovered", 700, nil, now.Add(2*time.Second))
	if r.SpeedBps != 0 {
		t.Fatalf("old transfer speed carried into new stream: %+v", r)
	}
}

func TestRuntimeBeginCaptureResetsOldSessionCounters(t *testing.T) {
	started := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	r := Runtime{
		State: "connecting", Detail: "checking", RecordingID: "old", Bytes: 1000,
		LastSegmentAt: &started, MissingSegments: 5, Segments: 10, Reconnects: 2,
		SegmentRetries: 3, RecoveredSegments: 4, RetryStreak: 2, NextRetryAt: &started,
		LastError: "bad", ErrorCode: "network", SpeedBps: 500, StartedAt: &started,
		LastCheck: &started,
	}
	r.BeginCapture("new")
	if r.RecordingID != "new" || r.State != "connecting" || r.Detail != "checking" || r.StartedAt != &started || r.LastCheck != &started {
		t.Fatalf("capture reset changed worker lifecycle: %+v", r)
	}
	if r.Bytes != 0 || r.SpeedBps != 0 || r.Segments != 0 || r.MissingSegments != 0 || r.Reconnects != 0 || r.SegmentRetries != 0 || r.RecoveredSegments != 0 || r.RetryStreak != 0 || r.LastError != "" || r.ErrorCode != "" || r.LastSegmentAt != nil || r.NextRetryAt != nil {
		t.Fatalf("new capture inherited old counters: %+v", r)
	}
}

func TestRuntimeSegmentRecoveryAndFailure(t *testing.T) {
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	r := Runtime{State: "recording", Bytes: 200}
	r.ReportFailure("network timeout", "network", true)
	if r.Reconnects != 1 || r.ErrorCode != "network" {
		t.Fatalf("capture failure not counted: %+v", r)
	}
	r.SegmentSaved(300, 2, now)
	if r.LastSegmentAt == nil || !r.LastSegmentAt.Equal(now) || r.Segments != 1 || r.MissingSegments != 2 || r.LastError != "" || r.ErrorCode != "" {
		t.Fatalf("durable segment did not resolve active failure: %+v", r)
	}
	// Writing progress does not publish byte counts: status updates own them.
	if r.Bytes != 200 {
		t.Fatalf("segment callback modified published byte count: %+v", r)
	}
	r.ReportFailure("probe error", "auth", false)
	r.SegmentSaved(200, 0, now.Add(time.Second))
	if r.Segments != 1 || r.MissingSegments != 0 || r.LastError != "probe error" {
		t.Fatalf("non-advancing progress hid a current error: %+v", r)
	}
	r.UpdateRecovery(7, 6)
	if r.SegmentRetries != 7 || r.RecoveredSegments != 6 {
		t.Fatalf("lost recovery counters: %+v", r)
	}
	r.ReportFailure("cancelled", "cancelled", true)
	r.ReportFailure("rendition change", "hls_change", true)
	if r.Reconnects != 1 {
		t.Fatalf("expected cancellation and stream change not to count as reconnections: %+v", r)
	}
}

func TestRuntimeRetryAndReadOnlyDisplay(t *testing.T) {
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	old := now.Add(-15 * time.Second)
	r := Runtime{State: "recording", LastSegmentAt: &old, SpeedBps: 4096}
	r.ScheduleRetry(now.Add(time.Minute).In(time.FixedZone("offset", 3*60*60)), 3)
	if r.NextRetryAt == nil || r.NextRetryAt.Location() != time.UTC || !r.NextRetryAt.Equal(now.Add(time.Minute)) || r.RetryStreak != 3 {
		t.Fatalf("retry deadline lost or not normalized: %+v", r)
	}
	stale := r.Display(now, 12*time.Second)
	if stale.SpeedBps != 0 || r.SpeedBps != 4096 {
		t.Fatalf("status snapshot modified active accounting: snapshot=%+v runtime=%+v", stale, r)
	}
	fresh := r.Display(old.Add(2*time.Second), 12*time.Second)
	if fresh.SpeedBps != 4096 {
		t.Fatalf("fresh speed hidden: %+v", fresh)
	}
	r.SetRetryDeadline(now.Add(2 * time.Minute))
	if r.RetryStreak != 3 || !r.NextRetryAt.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("cooldown changed retry streak: %+v", r)
	}
	r.ClearRetry()
	if r.NextRetryAt != nil || r.RetryStreak != 0 {
		t.Fatalf("retry state not cleared: %+v", r)
	}
}

func TestRuntimePreservesMonitoringJSONContract(t *testing.T) {
	r := Runtime{State: "recording", Bytes: 1024, SpeedBps: 23, ErrorCode: "network", Segments: 5}
	encoded, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"state": "recording", "bytes": float64(1024), "speed_bps": float64(23), "error_code": "network", "segments": float64(5)}
	for k, v := range want {
		if !reflect.DeepEqual(got[k], v) {
			t.Fatalf("monitoring field %q: got %v, want %v in %s", k, got[k], v, encoded)
		}
	}
	if _, present := got["recording_id"]; present {
		t.Fatal("optional empty recording ID changed JSON contract")
	}
}
