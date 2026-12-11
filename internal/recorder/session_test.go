package recorder

import (
	"testing"
	"time"
)

func TestReconnectDelayBounded(t *testing.T) {
	for i, want := range []time.Duration{2, 2, 4, 8, 16, 30, 30, 30} {
		if got := ReconnectDelay(i); got != want*time.Second {
			t.Errorf("streak %d: got %s want %s", i, got, want*time.Second)
		}
	}
}

func TestSessionRecoverAfterDurableProgress(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	s := NewSession(start, 40*time.Second, time.Minute)
	s.CaptureFailed()
	s.CaptureFailed()
	if d := s.ObserveProbe(start.Add(3*time.Second), true, true); d.RetryStreak != 2 || d.RetryAfter != 4*time.Second || d.State != ProbeLive {
		t.Fatalf("unexpected retry: %+v", d)
	}
	if restored := s.SegmentSaved(start.Add(10 * time.Second)); !restored {
		t.Fatal("first committed media after interruption must announce recovery")
	}
	if s.SegmentSaved(start.Add(11 * time.Second)) {
		t.Fatal("recovery announced twice")
	}
	if d := s.ObserveProbe(start.Add(12*time.Second), true, true); d.RetryStreak != 0 || d.RetryAfter != 2*time.Second {
		t.Fatalf("progress must reset exponential backoff: %+v", d)
	}
	if s.UncertainTooLong(start.Add(60 * time.Second)) {
		t.Fatal("committed progress did not extend the recovery window")
	}
	if !s.UncertainTooLong(start.Add(71 * time.Second)) {
		t.Fatal("uncertainty deadline was not enforced")
	}
}

func TestSessionOfflineGraceNeedsConsecutiveProof(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	s := NewSession(start, 5*time.Second, time.Minute)
	first := s.ObserveProbe(start, true, false)
	if first.State != ProbeOffline || first.RetryAfter != 2*time.Second {
		t.Fatalf("initial offline probe: %+v", first)
	}
	if near := s.ObserveProbe(start.Add(4*time.Second), true, false); near.State != ProbeOffline || near.RetryAfter != time.Second {
		t.Fatalf("should respect remaining grace period: %+v", near)
	}
	if end := s.ObserveProbe(start.Add(5*time.Second), true, false); end.State != ProbeEnded || end.RetryAfter != 0 {
		t.Fatalf("grace expiration must end session: %+v", end)
	}
	if unavailable := s.ObserveProbe(start.Add(6*time.Second), false, false); unavailable.State != ProbeUnavailable {
		t.Fatalf("failed probe is not proof that stream ended: %+v", unavailable)
	}
	if renewed := s.ObserveProbe(start.Add(7*time.Second), true, false); renewed.State != ProbeOffline {
		t.Fatalf("fresh offline observation must start new grace period: %+v", renewed)
	}
	if stopped := s.ObserveProbe(start.Add(11*time.Second), true, false); stopped.State != ProbeOffline {
		t.Fatalf("must not carry over disconnected proof: %+v", stopped)
	}
	if ended := s.ObserveProbe(start.Add(12*time.Second), true, false); ended.State != ProbeEnded {
		t.Fatalf("new full grace period must end: %+v", ended)
	}
}

func TestSessionFreshSegmentResetsOfflineProof(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	s := NewSession(start, 10*time.Second, time.Minute)
	_ = s.ObserveProbe(start, true, false)
	s.SegmentSaved(start.Add(9 * time.Second))
	if got := s.ObserveProbe(start.Add(11*time.Second), true, false); got.State != ProbeOffline {
		t.Fatalf("new media disproves previous offline period: %+v", got)
	}
	if got := s.ObserveProbe(start.Add(20*time.Second), true, false); got.State != ProbeOffline {
		t.Fatalf("grace ended before complete consecutive proof: %+v", got)
	}
}

func TestSessionCaptureEventsControlBackoff(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	s := NewSession(start, 10*time.Second, time.Minute)
	s.CaptureFailed()
	s.CaptureFailed()
	s.CaptureFailed()
	s.ResetBackoff()
	if d := s.ObserveProbe(start, true, true); d.RetryStreak != 0 {
		t.Fatalf("sequence reset should clear backoff: %+v", d)
	}
	if !s.SegmentSaved(start.Add(time.Second)) {
		t.Fatal("timeline reset must not erase an unannounced recovery")
	}
	s.CaptureFailed()
	s.ResetBackoff()
	if d := s.ObserveProbe(start.Add(2*time.Second), true, true); d.RetryStreak != 0 {
		t.Fatalf("discontinuity should clear backoff: %+v", d)
	}
}

func TestSessionLegacyRecoveryTimeoutBounded(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	for _, invalid := range []time.Duration{0, -time.Second, 25 * time.Second} {
		s := NewSession(start, 0, invalid)
		if s.UncertainTooLong(start.Add(599*time.Second)) || !s.UncertainTooLong(start.Add(600*time.Second)) {
			t.Fatalf("invalid uncertainty %v failed to use safe 10-minute fallback", invalid)
		}
	}
}
