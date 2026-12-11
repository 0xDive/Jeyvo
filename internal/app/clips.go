package app

// Short clips are explicit user operations on finalized media, never automatic
// edits of the original. Tasks survive restart and share the heavy-media queue.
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

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

type clipRequest struct {
	At     float64 `json:"at_seconds"`
	Before float64 `json:"before_seconds"`
	After  float64 `json:"after_seconds"`
	Exact  bool    `json:"exact,omitempty"`
}

func validClip(request clipRequest, duration float64) bool {
	if duration <= 0 || math.IsNaN(request.At) || math.IsInf(request.At, 0) || request.At < 0 || request.At >= duration {
		return false
	}
	if request.Before <= 0 || request.After <= 0 || request.Before > 300 || request.After > 300 {
		return false
	}
	if request.Exact && (request.Before+request.After < 0.5 || request.At-request.Before < -0.001 || request.At+request.After > duration+0.001) {
		return false
	}
	return !math.IsNaN(request.Before) && !math.IsNaN(request.After) && !math.IsInf(request.Before, 0) && !math.IsInf(request.After, 0)
}
func (a *API) clipPath(rec Record, jobID string) (string, error) {
	if !validSearchID(rec.ID) || !validSearchID(jobID) {
		return "", errors.New("Неверный ID клипа")
	}
	root := rootForRecord(rec, a.store.read().Settings)
	if !filepath.IsAbs(root) {
		return "", errors.New("Нет папки записи")
	}
	return filepath.Join(root, "Jeyvo_Clips", rec.ID, "clip-"+jobID+".mp4"), nil
}
func (m *Manager) runClip(ctx context.Context, j jobs.Job) error {
	rec, ok := findRecordByID(m.store.read().Recordings, j.RecordID)
	if !ok || rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) != 1 {
		return errors.New("Клип возможен только из готовой записи")
	}
	path := rec.Files[0].Path
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return errors.New("Исходное видео недоступно")
	}
	var request clipRequest
	if json.Unmarshal([]byte(j.Body), &request) != nil {
		return errors.New("Некорректная задача клипа")
	}
	duration := rec.Verification.DurationSeconds
	if duration <= 0 {
		duration = rec.DurationSeconds
	}
	if !validClip(request, duration) {
		return errors.New("Таймкод клипа вне видео")
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return err
	}
	api := &API{store: m.store}
	output, err := api.clipPath(rec, j.ID)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(output), 0750); err != nil {
		return err
	}
	if f, err := os.Lstat(output); err == nil {
		if f.Mode().IsRegular() && f.Size() > 1024 {
			if verified, verifyErr := mediaverify.Verify(ctx, output, 0); verifyErr == nil && verified.Status == "verified" && verified.DurationSeconds >= 0.5 {
				return nil
			}
		}
		return errors.New("Клип с таким ID уже существует, но повреждён")
	} else if !os.IsNotExist(err) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(output), ".jeyvo-clip-*.mp4")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer os.Remove(tempPath)
	start := math.Max(0, request.At-request.Before)
	length := math.Min(duration-start, request.Before+request.After)
	if length <= 0 {
		return errors.New("Пустой интервал клипа")
	}
	clipCtx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-ss", strconv.FormatFloat(start, 'f', 3, 64), "-i", path, "-t", strconv.FormatFloat(length, 'f', 3, 64), "-map", "0:v:0", "-map", "0:a?"}
	if request.Exact {
		// Stream copy would include frames from the preceding keyframe.
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "192k")
	} else {
		args = append(args, "-c", "copy", "-avoid_negative_ts", "make_zero")
	}
	args = append(args, "-sn", "-dn", "-movflags", "+faststart", "-f", "mp4", "-y", tempPath)
	out, err := backgroundCommandContext(clipCtx, ffmpeg, args...).CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 200 {
			message = message[len(message)-200:]
		}
		return fmt.Errorf("FFmpeg клип: %w: %s", err, message)
	}
	verify, err := mediaverify.Verify(clipCtx, tempPath, 0)
	if err != nil || verify.Status != "verified" || verify.DurationSeconds < 0.5 {
		return errors.New("Клип не прошёл FFprobe; исходная запись сохранена")
	}
	if request.Exact && math.Abs(verify.DurationSeconds-length) > 0.25 {
		return errors.New("Длительность клипа не соответствует выбранному интервалу")
	}
	if st, err := os.Lstat(path); err != nil || !os.SameFile(st, stat) {
		return errors.New("Исходная запись изменилась")
	}
	// Atomic publication within the clips directory; never overwrite an
	// existing file. A failed queue job keeps the original video untouched.
	if err := os.Link(tempPath, output); err != nil {
		return err
	}
	return nil
}
func (a *API) handleClips(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/clips/") {
		return false
	}
	rem := strings.TrimPrefix(r.URL.Path, "/api/clips/")
	id, tail, _ := strings.Cut(rem, "/")
	if !validSearchID(id) {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	rec, ok := findRecordByID(a.store.read().Recordings, id)
	if !ok {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	if strings.HasPrefix(tail, "file/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		jobID := strings.TrimPrefix(tail, "file/")
		if !validSearchID(jobID) || a.manager.queue == nil {
			httpapi.WriteError(w, 404, "Клип не найден")
			return true
		}
		job, err := a.manager.queue.Get(jobID)
		if err != nil || job.Kind != jobs.Clip || job.RecordID != id || job.State != jobs.Done {
			httpapi.WriteError(w, 404, "Клип не готов")
			return true
		}
		output, err := a.clipPath(rec, jobID)
		if err != nil {
			httpapi.WriteError(w, 404, "Клип не найден")
			return true
		}
		file, err := os.Open(output)
		if err != nil {
			httpapi.WriteError(w, 404, "Клип не найден")
			return true
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			httpapi.WriteError(w, 404, "Клип недоступен")
			return true
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "clip.mp4", info.ModTime(), file)
		return true
	}
	if tail != "" {
		httpapi.WriteError(w, 404, "Клип не найден")
		return true
	}
	if a.manager.queue == nil {
		httpapi.WriteError(w, 503, "Очередь недоступна")
		return true
	}
	switch r.Method {
	case http.MethodGet:
		results := []map[string]any{}
		for _, j := range a.manager.queue.List() {
			if j.Kind != jobs.Clip || j.RecordID != id {
				continue
			}
			var input clipRequest
			_ = json.Unmarshal([]byte(j.Body), &input)
			result := map[string]any{"id": j.ID, "state": j.State, "at_seconds": input.At, "before_seconds": input.Before, "after_seconds": input.After, "error": j.LastError, "created_at": j.CreatedAt}
			if j.State == jobs.Done {
				result["video_url"] = "/api/clips/" + id + "/file/" + j.ID
			}
			results = append(results, result)
		}
		httpapi.WriteJSON(w, 200, map[string]any{"clips": results})
	case http.MethodPost:
		var request clipRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			httpapi.WriteError(w, 400, "Укажите таймкод и границы клипа")
			return true
		}
		duration := rec.Verification.DurationSeconds
		if duration <= 0 {
			duration = rec.DurationSeconds
		}
		if rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) != 1 || !validClip(request, duration) {
			httpapi.WriteError(w, 409, "Нужен готовый файл и корректный интервал")
			return true
		}
		jobID := newID()
		data, _ := json.Marshal(request)
		_, err := a.manager.queue.Enqueue(jobs.Job{ID: jobID, Kind: jobs.Clip, RecordID: id, Body: string(data), Priority: -8})
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"id": jobID, "state": "pending", "note": "Клип добавлен в очередь; исходный файл не изменится"})
	default:
		httpapi.WriteError(w, 405, "Метод не поддерживается")
	}
	return true
}
