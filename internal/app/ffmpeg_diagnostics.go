package app

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediadiag"
)

// withJobMediaDiagnostics correlates external-media operations with their
// durable job and recording. Every event is bounded, redacted and written only
// to the rotating diagnostic journal. Command arguments and source URLs are
// intentionally NOT persisted (HLS URLs frequently contain OAuth tokens).
func (m *Manager) withJobMediaDiagnostics(ctx context.Context, job jobs.Job) context.Context {
	if m.diagnostics == nil {
		return ctx
	}
	return mediadiag.WithSink(ctx, func(ev mediadiag.Event) {
		tool := strings.ToLower(filepath.Base(ev.Tool))
		kind := "ffmpeg"
		if strings.Contains(tool, "ffprobe") {
			kind = "ffprobe"
		}
		level := "info"
		if ev.Stage == "failure" || ev.Stage == "output" && ev.Failed {
			level = "warning"
		}
		details := make(map[string]string, len(ev.Details)+1)
		for key, val := range ev.Details {
			details[key] = val
		}
		details["operation"] = string(job.Kind)
		msg := redactDiagnosticsUnbounded(ev.Message)
		// Redacted input is split only after all credentials/URLs have been
		// removed. Each journal row stays below its configured 1600-char cap.
		runes := []rune(msg)
		for len(runes) > 0 {
			n := minInt(len(runes), 1100)
			chunk := string(runes[:n])
			runes = runes[n:]
			if err := m.diagnostics.Append(MonitorEvent{At: time.Now().UTC(), Level: level, Kind: kind,
				RecordID: job.RecordID, JobID: job.ID, Code: ev.Stage, Message: chunk, Details: details}); err != nil {
				log.Printf("[warning] журнал FFmpeg недоступен: %v", err)
				break
			}
		}
	})
}
