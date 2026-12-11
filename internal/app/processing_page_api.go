package app

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

// The paginated endpoint is intentionally separate from the original /api/jobs
// snapshot, which is consumed by older clients and system monitoring.
// Grouping happens BEFORE pagination: no recording's operations are divided
// between record rows.
func (a *API) processingPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	view, group := q.Get("view"), q.Get("group")
	if view == "" {
		view = "active"
	}
	if group == "" {
		group = "operation"
	}
	if view != "active" && view != "failed" && view != "history" || (group != "record" && group != "operation") {
		httpapi.WriteError(w, http.StatusBadRequest, "неверный фильтр обработки")
		return
	}
	search := strings.TrimSpace(q.Get("q"))
	recordID := strings.TrimSpace(q.Get("record_id"))
	if len(search) > 160 || len(recordID) > 128 {
		httpapi.WriteError(w, http.StatusBadRequest, "слишком длинный запрос")
		return
	}
	limit := 20
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 50 {
			httpapi.WriteError(w, 400, "limit: 1–50")
			return
		}
		limit = n
	}
	offset := 0
	if q.Has("offset") {
		n, err := strconv.Atoi(q.Get("offset"))
		if err != nil || n < 0 || n > 100000 {
			httpapi.WriteError(w, 400, "offset: 0–100000")
			return
		}
		offset = n
	}
	records := make(map[string]Record)
	for _, rec := range a.store.read().Recordings {
		records[rec.ID] = rec
	}
	list := []jobs.Job{}
	if a.manager.queue != nil {
		list = a.manager.queue.List()
	}
	counts := map[string]int{"active": 0, "failed": 0, "history": 0}
	for _, job := range list {
		if !jobs.IsMedia(job.Kind) && job.Kind != jobs.Verify {
			continue
		}
		switch job.State {
		case jobs.Pending, jobs.Paused, jobs.Running, jobs.Cancelling:
			counts["active"]++
		case jobs.Failed:
			if openProcessingFailure(job, records) {
				counts["failed"]++
			} else {
				counts["history"]++
			}
		case jobs.Done:
			counts["history"]++
		}
	}
	// Sort by update time then ID so equal timestamps never reshuffle rows.
	sort.Slice(list, func(i, j int) bool {
		if !list[i].UpdatedAt.Equal(list[j].UpdatedAt) {
			return list[i].UpdatedAt.After(list[j].UpdatedAt)
		}
		return list[i].ID > list[j].ID
	})
	contains := func(job jobs.Job, rec Record) bool {
		if search == "" {
			return true
		}
		target := strings.ToLower(job.ID + " " + job.RecordID + " " + string(job.Kind) + " " + job.LastError + " " + rec.Name + " " + rec.Title)
		return strings.Contains(target, strings.ToLower(search))
	}
	accepted := func(job jobs.Job) bool {
		stopped := stoppedProcessingJob(job)
		closed := resolvedProcessingJob(job, records)
		switch view {
		case "active":
			return job.State == jobs.Pending || job.State == jobs.Paused || job.State == jobs.Running || job.State == jobs.Cancelling
		case "failed":
			return job.State == jobs.Failed && !stopped && !closed
		default:
			return job.State == jobs.Done || stopped || job.State == jobs.Failed && closed
		}
	}
	progress := a.manager.progressSnapshot()
	row := func(job jobs.Job) map[string]any {
		rec, exists := records[job.RecordID]
		label := strings.TrimSpace(rec.Name)
		if rec.Title != "" {
			label = strings.TrimSpace(label + " · " + rec.Title)
		}
		if !exists {
			label = "Запись недоступна"
			if job.Kind == jobs.ImportVOD {
				label = "Импорт VOD · подготовка медиатеки"
				var request vodImportRequest
				if json.Unmarshal([]byte(job.Body), &request) == nil {
					if id, err := parseVODURL(request.URL); err == nil {
						label = "Импорт " + strings.ToUpper(id.Platform[:1]) + id.Platform[1:] + " VOD " + id.ID
					}
				}
			}
		}
		state := job.State
		if stoppedProcessingJob(job) {
			state = "cancelled"
		} else if job.State == jobs.Failed && resolvedProcessingJob(job, records) {
			state = "resolved"
		}
		result := map[string]any{
			"id": job.ID, "record_id": job.RecordID, "record_name": label, "record_exists": exists,
			"record_status": rec.Status, "record_verification": rec.Verification.Status,
			"kind": job.Kind, "state": state, "attempts": job.Attempts, "priority": job.Priority,
			"last_error": redactDiagnostics(job.LastError), "updated_at": job.UpdatedAt, "created_at": job.CreatedAt, "due": job.Due,
		}
		if p, ok := progress[job.ID]; ok {
			result["progress"] = p
		}
		return result
	}
	items := make([]map[string]any, 0, limit)
	if group == "operation" {
		filtered := make([]jobs.Job, 0)
		for _, job := range list {
			if (!jobs.IsMedia(job.Kind) && job.Kind != jobs.Verify) || !accepted(job) || recordID != "" && job.RecordID != recordID || !contains(job, records[job.RecordID]) {
				continue
			}
			filtered = append(filtered, job)
		}
		total := len(filtered)
		for i := offset; i < total && i < offset+limit; i++ {
			items = append(items, row(filtered[i]))
		}
		httpapi.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "offset": offset, "limit": limit, "counts": counts, "group": group})
		return
	}
	type recordGroup struct {
		RecordID string
		Jobs     []jobs.Job
	}
	groups := []recordGroup{}
	pos := map[string]int{}
	for _, job := range list {
		if (!jobs.IsMedia(job.Kind) && job.Kind != jobs.Verify) || !accepted(job) || recordID != "" && job.RecordID != recordID || !contains(job, records[job.RecordID]) {
			continue
		}
		key := job.RecordID
		if key == "" {
			key = "job:" + job.ID
		}
		if idx, ok := pos[key]; ok {
			groups[idx].Jobs = append(groups[idx].Jobs, job)
		} else {
			pos[key] = len(groups)
			groups = append(groups, recordGroup{RecordID: job.RecordID, Jobs: []jobs.Job{job}})
		}
	}
	total := len(groups)
	for i := offset; i < total && i < offset+limit; i++ {
		g := groups[i]
		latest := g.Jobs[0]
		rec, exists := records[g.RecordID]
		item := row(latest)
		item["id"] = latest.ID
		item["jobs_count"] = len(g.Jobs)
		item["record_exists"] = exists
		item["record_status"] = rec.Status
		item["record_verification"] = rec.Verification.Status
		// The list includes a single concise outcome; details are in the journal.
		if view == "failed" {
			item["state"] = "failed"
		}
		items = append(items, item)
	}
	httpapi.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "offset": offset, "limit": limit, "counts": counts, "group": group})
}
