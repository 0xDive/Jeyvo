package app

// Integrity Center: a read-only view of the saved library and a bounded
// interface to the existing durable verification queue. Never modifies media
// or removes source parts. "verified" (FFprobe) is deliberately different
// from a complete FFmpeg decode.

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

type IntegrityRecord struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Title        string    `json:"title"`
	Platform     string    `json:"platform"`
	StartedAt    time.Time `json:"started_at"`
	Duration     float64   `json:"duration_seconds"`
	FileDuration float64   `json:"file_duration_seconds"`
	Bytes        int64     `json:"bytes"`
	SourceCount  int       `json:"source_count"`
	IsVOD        bool      `json:"is_vod"`
	State        string    `json:"state"` // full, seek, metadata, basic, pending, failed, missing, changed, active, partial
	Note         string    `json:"note"`
	CheckedAt    time.Time `json:"checked_at,omitempty"`
	CaptureGaps  uint64    `json:"capture_gaps"`
	HasChat      bool      `json:"has_chat"`
}

type IntegrityOverview struct {
	Total           int               `json:"total"`
	Counts          map[string]int    `json:"counts"`
	NeedsAttention  int               `json:"needs_attention"`
	NotFullyChecked int               `json:"not_fully_checked"`
	Items           []IntegrityRecord `json:"items"`
	Offset          int               `json:"offset"`
	Limit           int               `json:"limit"`
}

func integrityState(rec Record, inspectFile bool) IntegrityRecord {
	row := IntegrityRecord{ID: rec.ID, Name: rec.Name, Title: rec.Title, Platform: rec.Platform, StartedAt: rec.StartedAt,
		Duration: rec.DurationSeconds, FileDuration: rec.Verification.DurationSeconds, Bytes: rec.Bytes, SourceCount: len(rec.SourceFiles),
		IsVOD: rec.ImportVODID != "", CaptureGaps: rec.MissingSegments, HasChat: savedChatExists(rec), CheckedAt: rec.Verification.CheckedAt}
	switch {
	case rec.Status == "recording":
		row.State = "active"
		row.Note = "Захват продолжается"
		return row
	case rec.Status == "finalizing":
		row.State = "active"
		row.Note = "Файл обрабатывается"
		return row
	case len(rec.Files) != 1:
		row.State = "pending"
		row.Note = "Нет одного завершённого файла; проверьте исходные части"
		return row
	case rec.Verification.Status == "failed":
		row.State = "failed"
		row.Note = "Последняя проверка не пройдена"
	case rec.RecoveryPartial:
		row.State = "partial"
		row.Note = "Сохранена только часть трансляции"
	case rec.Verification.Status == "basic":
		row.State = "basic"
		row.Note = "Проверена лишь структура контейнера"
	case rec.Verification.Status != "verified":
		row.State = "pending"
		row.Note = "Проверка ещё не выполнялась"
	case strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") || strings.Contains(rec.Verification.Warning, "полное декодирование результата пройдено"):
		row.State = "full"
		row.Note = "Полное декодирование пройдено"
	case strings.Contains(rec.Verification.Warning, "контрольные перемотки"):
		row.State = "seek"
		row.Note = "Проверены отдельные перемотки, не все кадры"
	default:
		row.State = "metadata"
		row.Note = "Проверены метаданные FFprobe, не все кадры"
	}
	if rec.MissingSegments > 0 && row.State != "failed" && row.State != "partial" {
		row.Note += "; при захвате потеряны HLS-сегменты"
	}
	if !inspectFile {
		return row
	}
	// Only inspect the file explicitly registered in the persisted record;
	// no client path is accepted and no file contents are read in the handler.
	f := rec.Files[0]
	info, err := os.Lstat(f.Path)
	if err != nil || !info.Mode().IsRegular() {
		row.State = "missing"
		row.Note = "Зарегистрированный файл отсутствует или имеет небезопасный тип"
		return row
	}
	if f.Bytes > 0 && info.Size() != f.Bytes {
		row.State = "changed"
		row.Note = "Размер файла отличается от сохранённого в каталоге"
		return row
	}
	if !rec.Verification.CheckedAt.IsZero() && info.ModTime().After(rec.Verification.CheckedAt.Add(2*time.Second)) {
		row.State = "changed"
		row.Note = "Файл изменён после последней проверки"
		return row
	}
	return row
}

func buildIntegrityOverview(records []Record, query, state string, offset, limit int) IntegrityOverview {
	result := IntegrityOverview{Counts: map[string]int{}, Items: []IntegrityRecord{}, Offset: offset, Limit: limit}
	if limit < 1 || limit > 100 {
		limit = 50
		result.Limit = limit
	}
	if offset < 0 {
		offset = 0
		result.Offset = 0
	}
	rows := append([]Record(nil), records...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].StartedAt.After(rows[j].StartedAt) })
	q := strings.ToLower(strings.TrimSpace(query))
	for _, rec := range rows {
		// Read-only Lstat: surface missing and changed files in filters and counts.
		category := integrityState(rec, true)
		result.Counts[category.State]++
		if category.State == "failed" || category.State == "partial" || category.State == "missing" || category.State == "changed" {
			if !issueDismissed(rec) {
				result.NeedsAttention++
			}
		}
		if category.State != "full" && category.State != "active" {
			result.NotFullyChecked++
		}
		if q != "" && !strings.Contains(strings.ToLower(rec.Name+" "+rec.Title), q) {
			continue
		}
		if state != "" && state != category.State {
			continue
		}
		if result.Total >= offset && len(result.Items) < limit {
			result.Items = append(result.Items, category)
		}
		result.Total++
	}
	return result
}

func (a *API) handleIntegrityCenter(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/integrity" && r.URL.Path != "/api/integrity/verify" {
		return false
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/integrity" {
		q := r.URL.Query()
		limit, err := boundedQueryInt(q.Get("limit"), 50, 1, 100)
		if err != nil {
			httpapi.WriteError(w, 400, "Неверный лимит")
			return true
		}
		offset, err := boundedQueryInt(q.Get("offset"), 0, 0, 1000000)
		if err != nil {
			httpapi.WriteError(w, 400, "Неверная страница")
			return true
		}
		search := q.Get("q")
		state := q.Get("state")
		if len(search) > 120 || len(state) > 24 {
			httpapi.WriteError(w, 400, "Слишком длинный фильтр")
			return true
		}
		result := buildIntegrityOverview(a.store.read().Recordings, search, state, offset, limit)
		httpapi.WriteJSON(w, 200, result)
		return true
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/integrity/verify" {
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if len(body) != 3 {
			httpapi.WriteError(w, 400, "Укажите mode, scope и limit")
			return true
		}
		var opts struct {
			Mode  string `json:"mode"`
			Scope string `json:"scope"`
			Limit int    `json:"limit"`
		}
		if err = json.Unmarshal(body["mode"], &opts.Mode); err != nil {
			httpapi.WriteError(w, 400, "Неверный режим")
			return true
		}
		if err = json.Unmarshal(body["scope"], &opts.Scope); err != nil {
			httpapi.WriteError(w, 400, "Неверный набор записей")
			return true
		}
		if err = json.Unmarshal(body["limit"], &opts.Limit); err != nil {
			httpapi.WriteError(w, 400, "Неверный лимит")
			return true
		}
		if opts.Mode != "full" && opts.Mode != "fast" {
			httpapi.WriteError(w, 400, "Проверка: fast или full")
			return true
		}
		if opts.Scope != "unchecked" && opts.Scope != "problems" && opts.Scope != "all" {
			httpapi.WriteError(w, 400, "Неверный набор записей")
			return true
		}
		if opts.Limit < 1 || opts.Limit > 20 {
			httpapi.WriteError(w, 400, "Не больше 20 записей за раз")
			return true
		}
		if a.manager.queue == nil {
			httpapi.WriteError(w, 503, "Очередь недоступна")
			return true
		}
		submitted, skipped := 0, 0
		records := a.store.read().Recordings
		sort.SliceStable(records, func(i, j int) bool { return records[i].StartedAt.After(records[j].StartedAt) })
		for _, rec := range records {
			if submitted >= opts.Limit {
				break
			}
			if rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) != 1 {
				continue
			}
			row := integrityState(rec, true)
			if row.State == "missing" || row.State == "active" {
				continue
			}
			switch opts.Scope {
			case "unchecked":
				if row.State != "pending" && row.State != "basic" && row.State != "metadata" && row.State != "seek" {
					continue
				}
			case "problems":
				if row.State != "failed" && row.State != "changed" && row.State != "partial" {
					continue
				}
			}
			if row.State == "full" {
				continue
			}
			if err := a.queueVerification(rec.ID, opts.Mode); err != nil {
				skipped++
				continue
			}
			submitted++
		}
		httpapi.WriteJSON(w, 202, map[string]any{"queued": submitted, "skipped": skipped})
		return true
	}
	httpapi.WriteError(w, 405, "Метод не поддерживается")
	return true
}

func boundedQueryInt(raw string, def, minValue, maxValue int) (int, error) {
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minValue || n > maxValue {
		return 0, errors.New("неверное число")
	}
	return n, nil
}
