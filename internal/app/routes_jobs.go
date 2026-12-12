package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

func (a *API) routeJobs(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/api/jobs/page":
		a.processingPage(w, r)
		return true
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/jobs/"):
		id := strings.TrimPrefix(path, "/api/jobs/")
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "Неверный ID задачи")
			return true
		}
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь обработки недоступна")
			return true
		}
		job, err := a.manager.queue.Get(id)
		if err != nil {
			httpapi.WriteError(w, 404, "Задача не найдена")
			return true
		}
		if !jobs.IsMedia(job.Kind) || job.RecordID == "" || (job.State != jobs.Done && job.State != jobs.Failed) {
			httpapi.WriteError(w, 409, "Можно удалить только завершённую задачу без записи")
			return true
		}
		if err := a.removeOrphanJob(job); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	case r.Method == "POST" && path == "/api/jobs/resolve":
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь обработки недоступна")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var count int
		if len(body) != 1 {
			httpapi.WriteError(w, 400, "Выберите одну запись или операцию")
			return true
		}
		if raw, ok := body["record_id"]; ok {
			var recordID string
			if json.Unmarshal(raw, &recordID) != nil || len(recordID) > 128 || recordID == "" {
				httpapi.WriteError(w, 400, "Неверный ID записи")
				return true
			}
			// A failed import may never have produced a record. Resolve the
			// group's queued failures by their stored record ID in either case.
			count, err = a.manager.queue.ResolveRecordFailures(recordID, "manual")
		} else if raw, ok := body["job_id"]; ok {
			var jobID string
			if json.Unmarshal(raw, &jobID) != nil || len(jobID) > 128 || jobID == "" {
				httpapi.WriteError(w, 400, "Неверный ID задачи")
				return true
			}
			err = a.manager.queue.ResolveFailure(jobID)
			if err == nil {
				count = 1
			}
		} else {
			httpapi.WriteError(w, 400, "Укажите record_id или job_id")
			return true
		}
		if err != nil {
			httpapi.WriteError(w, 409, "Не удалось закрыть ошибку обработки")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "resolved": count})
		return true
	case r.Method == "GET" && path == "/api/jobs":
		names := map[string]string{}
		recordMap := map[string]Record{}
		for _, rec := range a.store.read().Recordings {
			recordMap[rec.ID] = rec
			name := strings.TrimSpace(rec.Name)
			if rec.Title != "" {
				name += " · " + rec.Title
			}
			names[rec.ID] = strings.TrimSpace(name)
		}
		result := queueSnapshot(a.manager.queue, names, recordMap)
		if a.manager.queue != nil {
			progress := a.manager.progressSnapshot()
			for _, row := range result["jobs"].([]map[string]any) {
				if p, ok := progress[row["id"].(string)]; ok {
					row["progress"] = p
				}
			}
		}
		httpapi.WriteJSON(w, 200, result)
		return true
	case r.Method == "POST" && strings.HasPrefix(path, "/api/jobs/") && strings.HasSuffix(path, "/cancel"):
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/jobs/"), "/cancel")
		if err := a.manager.cancelJob(id); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true})
		return true
	case r.Method == "POST" && strings.HasPrefix(path, "/api/jobs/") && (strings.HasSuffix(path, "/pause") || strings.HasSuffix(path, "/resume")):
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь обработки недоступна")
			return true
		}
		operation := "pause"
		if strings.HasSuffix(path, "/resume") {
			operation = "resume"
		}
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/jobs/"), "/"+operation)
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "Неверный ID задачи")
			return true
		}
		var err error
		if operation == "pause" {
			err = a.manager.queue.PausePending(id)
		} else {
			err = a.manager.queue.ResumePending(id)
		}
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "state": map[bool]string{true: "paused", false: "pending"}[operation == "pause"]})
		return true
	case r.Method == "POST" && strings.HasPrefix(path, "/api/jobs/") && strings.HasSuffix(path, "/priority"):
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var priority int
		if len(body) != 1 || json.Unmarshal(body["priority"], &priority) != nil {
			httpapi.WriteError(w, 400, "Укажите приоритет от -10 до 10")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/jobs/"), "/priority")
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь не готова")
			return true
		}
		if err := a.manager.queue.SetPriority(id, priority); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	case r.Method == "POST" && strings.HasPrefix(path, "/api/jobs/") && strings.HasSuffix(path, "/retry"):
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь обработки недоступна")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/jobs/"), "/retry")
		id = strings.TrimSuffix(id, "/")
		job, err := a.manager.queue.Get(id)
		if err != nil {
			httpapi.WriteError(w, 404, "Задача не найдена")
			return true
		}
		if job.State != jobs.Failed && job.Kind != jobs.Notify || job.State == jobs.Running || job.State == jobs.Cancelling || job.State == jobs.Done {
			httpapi.WriteError(w, 409, "Повтор доступен только после ошибки. Ожидающая задача уже стоит в очереди")
			return true
		}
		if job.Kind == jobs.Finalize {
			found := false
			for _, rec := range a.store.read().Recordings {
				if rec.ID != job.RecordID {
					continue
				}
				found = true
				rec.RemuxErrors = nil
				rec.Status = "finalizing"
				if err := a.store.updateRecord(rec); err != nil {
					httpapi.WriteError(w, 500, "Не удалось сохранить запись")
					return true
				}
				break
			}
			if !found {
				httpapi.WriteError(w, 404, "Запись для обработки не найдена")
				return true
			}
			// An explicit user retry uses CURRENT output / GPU options, while
			// automatic retries keep the settings from original capture.
			body, err := json.Marshal(snapshotProcessing(a.store.read().Settings))
			if err != nil || a.manager.queue.RequeueWithBody(id, string(body)) != nil {
				httpapi.WriteError(w, 500, "Не удалось обновить задачу обработки")
				return true
			}
		} else {
			if err := a.manager.queue.Requeue(id); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	}
	return false
}

// Keep the recording index stable between the existence check and removal.
// An offline drive does not make an indexed recording an orphan.
func (a *API) removeOrphanJob(job jobs.Job) error {
	a.store.mu.RLock()
	defer a.store.mu.RUnlock()
	for _, rec := range a.store.data.Recordings {
		if rec.ID == job.RecordID {
			return errors.New("У задачи есть запись в медиатеке")
		}
	}
	if err := a.manager.queue.RemoveFinished(job); err != nil {
		return errors.New("Не удалось удалить задачу. Обновите список и повторите попытку")
	}
	return nil
}
