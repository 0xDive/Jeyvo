package recorder

import "time"

// Runtime is the current status of one recording worker. The JSON field names
// are part of Jeyvo's established monitoring API and must remain stable.
type Runtime struct {
	State             string     `json:"state"`
	Detail            string     `json:"detail"`
	Bytes             int64      `json:"bytes"`
	SpeedBps          float64    `json:"speed_bps"`
	RecordingID       string     `json:"recording_id,omitempty"`
	LastSegmentAt     *time.Time `json:"last_segment_at,omitempty"`
	MissingSegments   uint64     `json:"missing_segments"`
	Segments          uint64     `json:"segments"`
	Reconnects        int        `json:"reconnects"`
	SegmentRetries    uint64     `json:"segment_retries"`
	RecoveredSegments uint64     `json:"recovered_segments"`
	RetryStreak       int        `json:"retry_streak"`
	NextRetryAt       *time.Time `json:"next_retry_at,omitempty"`
	LastError         string     `json:"last_error,omitempty"`
	ErrorCode         string     `json:"error_code,omitempty"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	LastCheck         *time.Time `json:"last_check,omitempty"`
}

// Health classifies a runtime snapshot at the caller's observation time.
func Health(r Runtime, stallTimeout int, now time.Time) (string, int) {
	seconds := 0
	if r.LastSegmentAt != nil {
		seconds = int(now.Sub(*r.LastSegmentAt).Seconds())
		if seconds < 0 {
			seconds = 0
		}
	}
	switch r.State {
	case "error":
		return "critical", seconds
	case "reconnecting":
		return "warning", seconds
	case "recording":
		if r.LastSegmentAt != nil && stallTimeout > 0 {
			if seconds >= stallTimeout {
				return "critical", seconds
			}
			if seconds >= stallTimeout/2 {
				return "warning", seconds
			}
		}
		if r.MissingSegments > 0 {
			return "warning", seconds
		}
		return "ok", seconds
	case "ads", "connecting":
		return "waiting", seconds
	default:
		return "idle", seconds
	}
}

// Transition records a worker state change and its current byte count. A rate
// is meaningful only for consecutive, advancing recording observations. The
// caller owns synchronization; Runtime itself deliberately has no mutex.
func (r *Runtime) Transition(state, detail string, bytes int64, started *time.Time, now time.Time) {
	previousState := r.State
	r.State = state
	r.Detail = detail
	if state == "recording" && previousState == "recording" && bytes > r.Bytes && r.LastCheck != nil {
		elapsed := now.Sub(*r.LastCheck).Seconds()
		if elapsed >= 0.2 {
			r.SpeedBps = float64(bytes-r.Bytes) / elapsed
		}
	} else {
		// Never reuse speed from a reconnecting or stalled source.
		r.SpeedBps = 0
	}
	r.Bytes = bytes
	r.StartedAt = started
	r.LastCheck = &now
}

// BeginCapture clears the previous capture's counters while preserving the
// worker's state/detail and timestamps. Those are updated by Transition.
func (r *Runtime) BeginCapture(recordingID string) {
	r.RecordingID = recordingID
	r.LastSegmentAt = nil
	r.MissingSegments = 0
	r.Segments = 0
	r.Reconnects = 0
	r.SegmentRetries = 0
	r.RecoveredSegments = 0
	r.RetryStreak = 0
	r.NextRetryAt = nil
	r.LastError = ""
	r.ErrorCode = ""
	r.SpeedBps = 0
	r.Bytes = 0
}

// SegmentSaved handles a progress callback from the durable HLS writer. The
// byte count itself is published separately by Transition, preserving the
// distinction between segment writes and periodic status reporting.
func (r *Runtime) SegmentSaved(bytesWritten int64, missing uint64, now time.Time) {
	if bytesWritten > r.Bytes {
		r.LastSegmentAt = &now
		r.Segments++
		r.LastError = ""
		r.ErrorCode = ""
	}
	r.MissingSegments = missing
}

// ReportFailure keeps network/probe failures visible and increments the
// reconnect counter only for actual retryable capture interruptions.
func (r *Runtime) ReportFailure(message, code string, reconnect bool) {
	r.LastError = message
	r.ErrorCode = code
	if reconnect && code != "cancelled" && code != "hls_change" {
		r.Reconnects++
	}
}

func (r *Runtime) UpdateRecovery(retries, recovered uint64) {
	r.SegmentRetries = retries
	r.RecoveredSegments = recovered
}

// ScheduleRetry stores an absolute UTC deadline with its current retry streak.
func (r *Runtime) ScheduleRetry(until time.Time, streak int) {
	r.SetRetryDeadline(until)
	r.RetryStreak = streak
}

// SetRetryDeadline also handles cooldowns without resetting their retry count.
func (r *Runtime) SetRetryDeadline(until time.Time) {
	value := until.UTC()
	r.NextRetryAt = &value
}

func (r *Runtime) ClearRetry() {
	r.NextRetryAt = nil
	r.RetryStreak = 0
}

// Display returns a monitoring snapshot with stale transfer speed hidden.
// It does not change the stored runtime or a worker's accounting counters.
func (r Runtime) Display(now time.Time, staleAfter time.Duration) Runtime {
	if r.LastSegmentAt != nil && now.Sub(*r.LastSegmentAt) > staleAfter {
		r.SpeedBps = 0
	}
	return r
}
