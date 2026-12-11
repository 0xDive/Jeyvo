package app

import (
	"strings"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func stoppedProcessingJob(j jobs.Job) bool {
	return j.State == jobs.Failed && strings.HasPrefix(j.LastError, "Остановлено пользователем")
}

// Resolved job failures are historical audit events, not current system faults.
// The timestamp rule migrates failures predating a verified repair without
// rewriting thousands of existing persisted jobs. A later failure stays open.
func resolvedProcessingJob(j jobs.Job, records map[string]Record) bool {
	if !j.ResolvedAt.IsZero() {
		return true
	}
	if j.State != jobs.Failed || (j.Kind != jobs.Verify && j.Kind != jobs.Repair && j.Kind != jobs.Finalize) {
		return false
	}
	rec, ok := records[j.RecordID]
	return ok && rec.Verification.Status == "verified" && !rec.Verification.CheckedAt.IsZero() && rec.Verification.CheckedAt.After(j.UpdatedAt)
}

func openProcessingFailure(j jobs.Job, records map[string]Record) bool {
	return j.State == jobs.Failed && !stoppedProcessingJob(j) && !resolvedProcessingJob(j, records)
}
