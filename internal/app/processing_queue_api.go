package app

import (
	"sort"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// queueSnapshot never exposes job bodies (Telegram messages / processing
// options). Pending media is displayed in the SAME order as the dispatcher.
// Notifications appear only after media rows for compatibility with clients.
func queueSnapshot(queue *jobs.Queue, names map[string]string, records ...map[string]Record) map[string]any {
	var recordMap map[string]Record
	if len(records) > 0 {
		recordMap = records[0]
	}
	rows := []map[string]any{}
	counts := map[string]int{"pending": 0, "paused": 0, "running": 0, "cancelling": 0, "cancelled": 0, "failed": 0, "done": 0, "resolved": 0}
	if queue == nil {
		return map[string]any{"jobs": rows, "counts": counts}
	}
	list := queue.List()
	now := time.Now()
	position := map[string]int{}
	var eligible []jobs.Job
	for _, j := range list {
		if !jobs.IsMedia(j.Kind) && j.Kind != jobs.Verify {
			continue
		}
		if stoppedProcessingJob(j) {
			counts["cancelled"]++
		} else if j.State == jobs.Failed && !openProcessingFailure(j, recordMap) {
			// Keep historical tasks, but don't report an old problem as active.
			counts["resolved"]++
		} else {
			counts[string(j.State)]++
		}
		if jobs.IsMedia(j.Kind) && j.State == jobs.Pending && !j.Due.After(now) {
			eligible = append(eligible, j)
		}
	}
	jobs.SortMedia(eligible)
	for i, j := range eligible {
		position[j.ID] = i + 1
	}
	rank := func(j jobs.Job) int {
		if j.Kind == jobs.Notify {
			return 5
		}
		switch j.State {
		case jobs.Running:
			return 0
		case jobs.Cancelling:
			return 1
		case jobs.Pending, jobs.Paused:
			return 2
		case jobs.Failed:
			return 3
		default:
			return 4
		}
	}
	sort.Slice(list, func(i, k int) bool {
		a, b := list[i], list[k]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if a.State == jobs.Pending && b.State == jobs.Pending && jobs.IsMedia(a.Kind) && jobs.IsMedia(b.Kind) {
			ae, be := !a.Due.After(now), !b.Due.After(now)
			if ae != be {
				return ae
			}
			if ae && a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
			if !a.Due.Equal(b.Due) && !ae {
				return a.Due.Before(b.Due)
			}
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.Before(b.CreatedAt)
			}
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	for _, j := range list {
		state := j.State
		if j.State == jobs.Failed && !openProcessingFailure(j, recordMap) && !stoppedProcessingJob(j) {
			state = "resolved"
		}
		row := map[string]any{"id": j.ID, "kind": j.Kind, "record_id": j.RecordID, "state": state,
			"attempts": j.Attempts, "last_error": redactDiagnostics(j.LastError), "created_at": j.CreatedAt, "updated_at": j.UpdatedAt,
			"due": j.Due, "priority": j.Priority}
		if name := names[j.RecordID]; name != "" && j.Kind != jobs.Notify {
			row["record_name"] = name
		}
		if pos := position[j.ID]; pos > 0 {
			row["queue_position"] = pos
		}
		rows = append(rows, row)
		if len(rows) >= 100 {
			break
		}
	}
	return map[string]any{"jobs": rows, "counts": counts}
}
