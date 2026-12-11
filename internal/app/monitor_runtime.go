package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// These counters track the native Go HLS capture; ffmpeg is used only by
// optional *post-processing*, not for downloading live segments.
func (m *Manager) beginCapture(w *worker, recID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.BeginCapture(recID)
	m.runtimes[w.channel.ID] = r
}

func (m *Manager) captureProgress(w *worker, bytesWritten int64, missing uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.SegmentSaved(bytesWritten, missing, time.Now().UTC())
	m.runtimes[w.channel.ID] = r
}

func (m *Manager) probeFailure(w *worker, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.ReportFailure(redactDiagnostics(shortError(err)), classifyCaptureFailure(err), false)
	m.runtimes[w.channel.ID] = r
}

func classifyCaptureFailure(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errDiskLow):
		return "disk_low"
	case errors.Is(err, errStalled):
		return "hls_stalled"
	case errors.Is(err, errHLSSequenceReset):
		return "hls_sequence_reset"
	case errors.Is(err, errDiscontinuity):
		return "hls_change"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "network_timeout"
	}
	var httpErr *hlsHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case 401, 403:
			return "auth"
		case 404, 410:
			return "hls_missing"
		case 429:
			return "rate_limited"
		default:
			if httpErr.Code >= 500 {
				return "upstream"
			}
		}
	}
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "content-range"), strings.Contains(s, "range-запрос"):
		return "hls_range"
	case strings.Contains(s, "http 401"), strings.Contains(s, "http 403"), strings.Contains(s, "unauthorized"), strings.Contains(s, "forbidden"):
		return "auth"
	case strings.Contains(s, "http 404"), strings.Contains(s, "http 410"):
		return "hls_missing"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline"), strings.Contains(s, "connection"), strings.Contains(s, "goaway"), strings.Contains(s, "refused_stream"), strings.Contains(s, "reset by peer"), strings.Contains(s, "no such host"):
		return "network"
	case strings.Contains(s, "segment"), strings.Contains(s, "сегмент"), strings.Contains(s, "fragment"):
		return "hls_segment"
	case strings.Contains(s, "playlist"), strings.Contains(s, "плейлист"):
		return "hls_playlist"
	case strings.Contains(s, "audio"), strings.Contains(s, "mux"):
		return "media"
	case strings.Contains(s, "space"), strings.Contains(s, "места"):
		return "disk_io"
	default:
		return "capture_error"
	}
}

func (m *Manager) captureFailure(w *worker, err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.ReportFailure(redactDiagnostics(shortError(err)), classifyCaptureFailure(err), true)
	m.runtimes[w.channel.ID] = r
}

// Preserve the package-local name used by API and integration tests.
func runtimeHealth(r Runtime, stallTimeout int, now time.Time) (string, int) {
	return recorder.Health(r, stallTimeout, now)
}

type MonitorChannel struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Platform          string  `json:"platform"`
	Enabled           bool    `json:"enabled"`
	Runtime           Runtime `json:"runtime"`
	Health            string  `json:"health"`
	SegmentAgeSeconds int     `json:"segment_age_seconds"`
}

type MonitorSnapshot struct {
	At              time.Time        `json:"at"`
	Channels        []MonitorChannel `json:"channels"`
	Summary         map[string]int   `json:"summary"`
	SamplingSeconds int              `json:"sampling_seconds"`
	LastSample      *time.Time       `json:"last_sample,omitempty"`
}

func (m *Manager) monitorSnapshot() MonitorSnapshot {
	now := time.Now().UTC()
	data := m.store.read()
	statuses := m.statuses()
	snap := MonitorSnapshot{At: now, Channels: []MonitorChannel{}, Summary: map[string]int{"recording": 0, "warning": 0, "critical": 0, "offline": 0}, SamplingSeconds: 10}
	for _, ch := range data.Channels {
		r, ok := statuses[ch.ID]
		if !ok {
			r = Runtime{State: "waiting", Detail: "Ожидание"}
		}
		health, age := runtimeHealth(r, data.Settings.StallTimeout, now)
		// A diagnostic ZIP embeds this same response. Error strings from HTTP
		// and HLS libraries may contain signed URLs or raw credentials.
		r.Detail = redactDiagnostics(r.Detail)
		r.LastError = redactDiagnostics(r.LastError)
		entry := MonitorChannel{ID: ch.ID, Name: redactDiagnostics(ch.Name), Platform: platform(ch.URL), Enabled: ch.Enabled, Runtime: r, Health: health, SegmentAgeSeconds: age}
		snap.Channels = append(snap.Channels, entry)
		if r.State == "recording" || r.State == "ads" {
			snap.Summary["recording"]++
		}
		if health == "warning" || health == "critical" {
			snap.Summary[health]++
		}
		if r.State == "offline" {
			snap.Summary["offline"]++
		}
	}
	if m.telemetry != nil {
		recent := m.telemetry.History(now.Add(-time.Minute), 1).Points
		if len(recent) > 0 {
			t := recent[len(recent)-1].At
			snap.LastSample = &t
		}
	}
	return snap
}

func (m *Manager) captureRecoveryCounts(w *worker, retries, recovered uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.UpdateRecovery(retries, recovered)
	m.runtimes[w.channel.ID] = r
}
func (m *Manager) scheduleReconnect(w *worker, d time.Duration, streak int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.ScheduleRetry(time.Now().UTC().Add(d), streak)
	m.runtimes[w.channel.ID] = r
}
func (m *Manager) clearReconnectWait(w *worker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.ClearRetry()
	m.runtimes[w.channel.ID] = r
}
