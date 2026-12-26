package app

import (
	"encoding/json"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// enqueueAutoFullVerify runs ONLY for an explicitly chosen 'full' setting.
// Reconciled files that have not yet been decoded use the same serial worker.
// A deterministic ID ensures retries/crashes never enqueue duplicates.
func (m *Manager) enqueueAutoFullVerify(rec Record, opts processingSettings) error {
	if opts.VerifyMode != "full" || len(rec.Files) != 1 || rec.Verification.Status != "verified" || rec.Verification.FullyDecoded() {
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
