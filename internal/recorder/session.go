package recorder

import "time"

// Session tracks the recovery policy for one HLS recording. It deliberately
// knows nothing about playlists, files, HTTP, or application state: callers
// execute the returned decisions and persist recording metadata themselves.
// A Session belongs to one capture goroutine and is not safe for concurrent use.
// Times must come from the same clock (time.Now for production).
type Session struct {
	lastSegmentAt time.Time
	offlineSince  time.Time
	failures      int
	awaitingMedia bool
	endGrace      time.Duration
	maxUncertain  time.Duration
}

// NewSession starts a capture's recovery window. Invalid/legacy uncertainty
// settings use the established 10-minute fallback, not an unbounded retry.
func NewSession(now time.Time, endGrace, maxUncertain time.Duration) *Session {
	if maxUncertain < 30*time.Second {
		maxUncertain = 10 * time.Minute
	}
	if endGrace < 0 {
		endGrace = 0
	}
	return &Session{lastSegmentAt: now, endGrace: endGrace, maxUncertain: maxUncertain}
}

// SegmentSaved advances the recovery clock only after a durable media write.
// It reports a recovered connection exactly once, even when subsequent
// progress callbacks belong to the same capture part.
func (s *Session) SegmentSaved(at time.Time) (restored bool) {
	restored = s.awaitingMedia
	s.lastSegmentAt = at
	s.offlineSince = time.Time{}
	s.awaitingMedia = false
	s.failures = 0
	return restored
}

// CaptureFailed records a transport interruption that needs a new probe.
func (s *Session) CaptureFailed() {
	s.failures++
	s.awaitingMedia = true
}

// ResetBackoff clears retry delay after a sequence reset or discontinuity.
// Missing-segment accounting and the recovery notification are unaffected.
func (s *Session) ResetBackoff() { s.failures = 0 }

// UncertainTooLong is true when no committed media has arrived within the
// configured window, regardless of the origin's unreliable "live" status.
func (s *Session) UncertainTooLong(now time.Time) bool {
	return !now.Before(s.lastSegmentAt.Add(s.maxUncertain))
}

// ProbeState describes what the platform reported after an interrupted part.
type ProbeState uint8

const (
	ProbeLive ProbeState = iota
	ProbeOffline
	ProbeUnavailable
	ProbeEnded
)

// ProbeDecision is a pure recommendation; the application owns the network
// retry, cancellation, alerts and source URL update.
type ProbeDecision struct {
	State       ProbeState
	RetryAfter  time.Duration
	RetryStreak int
}

// ObserveProbe applies the post-capture platform probe to the recovery state.
// A temporary offline observation requires a full grace period before ending
// the record. Failed probes never count as confirmation of stream end.
func (s *Session) ObserveProbe(at time.Time, succeeded, live bool) ProbeDecision {
	d := ProbeDecision{RetryAfter: ReconnectDelay(s.failures), RetryStreak: s.failures}
	switch {
	case succeeded && live:
		s.offlineSince = time.Time{}
		d.State = ProbeLive
	case succeeded:
		if s.offlineSince.IsZero() {
			s.offlineSince = at
		}
		if !at.Before(s.offlineSince.Add(s.endGrace)) {
			d.State = ProbeEnded
			d.RetryAfter = 0
			return d
		}
		d.State = ProbeOffline
		remaining := s.offlineSince.Add(s.endGrace).Sub(at)
		if remaining > 0 && remaining < d.RetryAfter {
			d.RetryAfter = remaining
		}
	default:
		s.offlineSince = time.Time{}
		d.State = ProbeUnavailable
	}
	return d
}

// ReconnectDelay provides the same deterministic 2/4/8/16/30-second backoff
// used by HLS capture before this policy was separated from the application.
func ReconnectDelay(failures int) time.Duration {
	if failures <= 0 {
		return 2 * time.Second
	}
	shift := failures - 1
	if shift > 4 {
		shift = 4
	}
	sec := 2 << shift
	if sec > 30 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}
