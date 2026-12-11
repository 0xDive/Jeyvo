package app

// Persisted decode-level quality map. The worker runs in the same durable
// heavy-media queue as FFmpeg verification. A map cannot certify a whole file:
// only the existing full decode does that. Green bins mean checked intervals.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

type qualityRegion struct {
	From  float64 `json:"from_seconds"`
	To    float64 `json:"to_seconds"`
	State string  `json:"state"`
	Error string  `json:"error,omitempty"`
}
type savedQualityMap struct {
	Version   int             `json:"version"`
	RecordID  string          `json:"record_id"`
	Path      string          `json:"-"`
	FileSize  int64           `json:"file_size"`
	Modified  int64           `json:"modified_unix_nano"`
	CheckedAt time.Time       `json:"checked_at"`
	Complete  bool            `json:"complete"`
	Regions   []qualityRegion `json:"regions"`
	Damaged   int             `json:"damaged"`
}

func qualityMapPath(store *Store, id string) string {
	return filepath.Join(filepath.Dir(store.file), "quality-maps", id+".json")
}
func (m *Manager) createQualityMap(ctx context.Context, j jobs.Job) error {
	rec, ok := findRecordByID(m.store.read().Recordings, j.RecordID)
	if !ok || rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) != 1 {
		return os.ErrNotExist
	}
	path := rec.Files[0].Path
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("Видео недоступно")
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return err
	}
	duration := rec.Verification.DurationSeconds
	if duration <= 0 {
		duration = rec.DurationSeconds
	}
	if duration <= 0 || duration > 7*24*3600 {
		return errors.New("Неизвестна длительность видео")
	}
	window := math.Max(60, math.Ceil(duration/360)*1) // maximum 360 intervals; all frames in each interval
	if window > 1800 {
		window = 1800
	}
	result := savedQualityMap{Version: 1, RecordID: rec.ID, Path: path, FileSize: st.Size(), Modified: st.ModTime().UnixNano(), CheckedAt: time.Now().UTC(), Regions: []qualityRegion{}}
	for start := float64(0); start < duration; start += window {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := math.Min(duration, start+window)
		// Decode entire selected interval, stop on the first decoder error.
		stepCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
		cmd := backgroundCommandContext(stepCtx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-xerror", "-err_detect", "explode", "-ss", strconv.FormatFloat(start, 'f', 3, 64), "-i", path, "-t", strconv.FormatFloat(end-start, 'f', 3, 64), "-map", "0:v:0", "-an", "-sn", "-dn", "-f", "null", "-")
		output, e := cmd.CombinedOutput()
		cancel()
		region := qualityRegion{From: start, To: end, State: "ok"}
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			region.State = "damaged"
			result.Damaged++
			region.Error = shortError(fmt.Errorf("%s: %w", strings.TrimSpace(string(output)), e))
		}
		result.Regions = append(result.Regions, region)
	}
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return errors.New("Видео изменилось во время проверки")
	}
	result.Complete = true
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(qualityMapPath(m.store, rec.ID)), 0700); err != nil {
		return err
	}
	if err = atomicfile.Write(qualityMapPath(m.store, rec.ID), data, 0600); err != nil {
		return err
	}
	if result.Damaged > 0 {
		latest, ok := findRecordByID(m.store.read().Recordings, rec.ID)
		if ok && len(latest.Files) == 1 && latest.Files[0].Path == path {
			latest.Verification.Status = "failed"
			latest.Verification.Warning = fmt.Sprintf("Карта декодирования: повреждено интервалов %d из %d", result.Damaged, len(result.Regions))
			latest.Verification.CheckedAt = result.CheckedAt
			_ = m.store.updateRecord(latest)
		}
	}
	return nil
}
func (a *API) getQualityMap(rec Record) (savedQualityMap, error) {
	var data savedQualityMap
	file, err := os.ReadFile(qualityMapPath(a.store, rec.ID))
	if err != nil {
		return data, err
	}
	if len(file) > 2<<20 || json.Unmarshal(file, &data) != nil || data.Version != 1 || data.RecordID != rec.ID || !data.Complete || len(data.Regions) > 12000 {
		return savedQualityMap{}, errors.New("Неверная карта")
	}
	if len(rec.Files) != 1 {
		return savedQualityMap{}, errors.New("Видео отсутствует")
	}
	st, err := os.Lstat(rec.Files[0].Path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != data.FileSize || st.ModTime().UnixNano() != data.Modified {
		return savedQualityMap{}, errors.New("Карта устарела")
	}
	return data, nil
}
func (a *API) handleQualityMap(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/integrity/map/") && !strings.HasPrefix(path, "/api/integrity/repair-batch") {
		return false
	}
	if path == "/api/integrity/repair-batch" {
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 1 {
			httpapi.WriteError(w, 400, "Укажите limit")
			return true
		}
		var limit int
		if json.Unmarshal(body["limit"], &limit) != nil || limit < 1 || limit > 20 {
			httpapi.WriteError(w, 400, "От 1 до 20 записей")
			return true
		}
		queued := 0
		skipped := 0
		for _, rec := range a.store.read().Recordings {
			if queued >= limit {
				break
			}
			status := integrityState(rec, true).State
			if status != "failed" && status != "partial" && status != "changed" {
				continue
			}
			if len(rec.Files) == 0 || rec.Status == "recording" || rec.Status == "finalizing" {
				continue
			}
			if err := a.queueRecovery(rec.ID, "copy"); err != nil {
				skipped++
				continue
			}
			queued++
		}
		httpapi.WriteJSON(w, 202, map[string]any{"queued": queued, "skipped": skipped})
		return true
	}
	id := strings.TrimPrefix(path, "/api/integrity/map/")
	if !validSearchID(id) || strings.Contains(id, "/") {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	rec, ok := findRecordByID(a.store.read().Recordings, id)
	if !ok {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	if r.Method == http.MethodGet {
		saved, err := a.getQualityMap(rec)
		response := map[string]any{"available": err == nil, "regions": []qualityRegion{}}
		if err == nil {
			response["regions"] = saved.Regions
			response["checked_at"] = saved.CheckedAt
			response["damaged"] = saved.Damaged
		}
		if timeline, e := readCaptureTimeline(rec); e == nil {
			response["capture"] = timeline
		}
		httpapi.WriteJSON(w, 200, response)
		return true
	}
	if r.Method != http.MethodPost {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	body, err := httpapi.DecodePatch(r)
	if err != nil || len(body) != 0 {
		httpapi.WriteError(w, 400, "Передайте пустой объект")
		return true
	}
	if rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) != 1 {
		httpapi.WriteError(w, 409, "Нужно завершённое видео")
		return true
	}
	if a.manager.queue == nil {
		httpapi.WriteError(w, 503, "Очередь недоступна")
		return true
	}
	for _, j := range a.manager.queue.List() {
		if j.RecordID == id && j.Kind == jobs.QualityMap && (j.State == jobs.Pending || j.State == jobs.Running) {
			httpapi.WriteError(w, 409, "Карта уже проверяется")
			return true
		}
	}
	jobID, e := uniqueMediaJobID("qualitymap")
	if e != nil {
		httpapi.WriteError(w, 500, "Ошибка задания")
		return true
	}
	_, e = a.manager.queue.Enqueue(jobs.Job{ID: jobID, Kind: jobs.QualityMap, RecordID: id, Priority: -2})
	if e != nil {
		httpapi.WriteError(w, 409, e.Error())
		return true
	}
	httpapi.WriteJSON(w, 202, map[string]any{"job_id": jobID})
	return true
}
