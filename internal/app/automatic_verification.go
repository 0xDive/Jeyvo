package app

import (
	"encoding/json"
	"strings"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// enqueueAutoFullVerify runs ONLY for an explicitly chosen 'full' setting.
// Fast verification still takes place before publishing the MP4; FFmpeg's
// resource-intensive full decode is processed by the same durable, serial
// media worker as remux/repair/transcoding, never in a second competing worker.
// A deterministic ID ensures retries/crashes never enqueue duplicates.
func (m *Manager) enqueueAutoFullVerify(rec Record, opts processingSettings) error {
	if opts.VerifyMode != "full" || len(rec.Files) != 1 || rec.Verification.Status != "verified" || strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") {
		return nil
	}
	if m.queue == nil {
		return m.queueErr
	}
	body, err := json.Marshal(map[string]string{"mode": "full"})
	if err != nil {
		return err
	}
	_, err = m.queue.Enqueue(jobs.Job{ID: "auto_full_" + rec.ID, Kind: jobs.Verify, RecordID: rec.ID, Body: string(body)})
	return err
}
