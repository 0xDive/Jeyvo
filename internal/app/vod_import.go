package app

// Native VOD import: platform metadata and HLS are fetched over HTTPS by the
// application's own Go clients. No yt-dlp, TwitchDownloaderCLI or shell tools
// are invoked. FFprobe, if installed, is only an optional post-import check.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

type vodImportRequest struct {
	URL      string `json:"url"`
	Quality  string `json:"quality"`
	Video    bool   `json:"video"`
	Chat     bool   `json:"chat"`
	RecordID string `json:"record_id,omitempty"`
	Root     string `json:"root,omitempty"`
}
type vodIdentity struct{ Platform, ID, Channel, URL string }

var twitchVODPath = regexp.MustCompile(`^/videos/([0-9]{6,18})/?$`)
var kickVODPath = regexp.MustCompile(`^/([a-zA-Z0-9_-]{1,50})/videos/([0-9a-fA-F]{8}-(?:[0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12})/?$`)

func parseVODURL(input string) (vodIdentity, error) {
	raw := strings.TrimSpace(input)
	if len(raw) < 15 || len(raw) > 320 {
		return vodIdentity{}, errors.New("Укажите ссылку на конкретный VOD Twitch или Kick")
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Port() != "" || u.Fragment != "" || u.RawPath != "" {
		return vodIdentity{}, errors.New("Нужна прямая HTTPS-ссылка на VOD")
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "twitch.tv", "www.twitch.tv", "m.twitch.tv":
		if m := twitchVODPath.FindStringSubmatch(u.Path); m != nil {
			return vodIdentity{Platform: "twitch", ID: m[1], URL: "https://www.twitch.tv/videos/" + m[1]}, nil
		}
	case "kick.com", "www.kick.com":
		if m := kickVODPath.FindStringSubmatch(u.Path); m != nil {
			return vodIdentity{Platform: "kick", Channel: strings.ToLower(m[1]), ID: strings.ToLower(m[2]), URL: "https://kick.com/" + strings.ToLower(m[1]) + "/videos/" + strings.ToLower(m[2])}, nil
		}
	}
	return vodIdentity{}, errors.New("Ссылка должна вести на Twitch /videos/ID либо Kick /канал/videos/UUID")
}
func validateVODRequest(body vodImportRequest) (vodImportRequest, vodIdentity, error) {
	id, err := parseVODURL(body.URL)
	if err != nil {
		return body, id, err
	}
	body.URL = id.URL
	if !body.Video {
		return body, id, errors.New("Импорт VOD поддерживает только видео; исторический чат не загружается")
	}
	if body.RecordID != "" {
		return body, id, errors.New("Привязка к существующей записи при загрузке VOD не поддерживается")
	}
	// Backward compatibility: 4.39.x persisted chat=true with video=true.
	// Do not re-run the failed chat stage on retry after MP4 was published.
	body.Chat = false
	switch body.Quality {
	case "", "best":
		body.Quality = "best"
	case "1080", "720", "480":
	default:
		return body, id, errors.New("Качество: best, 1080, 720 или 480")
	}
	return body, id, nil
}
func findRecordByID(records []Record, id string) (Record, bool) {
	for _, r := range records {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}
func (a *API) handleVODImports(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/vod-imports" && path != "/api/vod-imports/capabilities" && !strings.HasPrefix(path, "/api/vod-imports/") {
		return false
	}
	if a.manager.queue == nil {
		httpapi.WriteError(w, 503, "Очередь медиа недоступна")
		return true
	}
	switch {
	case r.Method == http.MethodGet && path == "/api/vod-imports/capabilities":
		httpapi.WriteJSON(w, 200, map[string]any{"native": true, "twitch_video": true, "twitch_chat": false, "kick_video": true, "kick_chat": false, "note": "Прямые API Twitch/Kick могут ограничивать доступ к частным или удалённым архивам"})
		return true
	case r.Method == http.MethodGet && path == "/api/vod-imports":
		progress := a.manager.progressSnapshot()
		list := a.manager.queue.List()
		sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
		rows := make([]map[string]any, 0)
		records := a.store.read().Recordings
		for _, j := range list {
			if j.Kind != jobs.ImportVOD {
				continue
			}
			var request vodImportRequest
			if json.Unmarshal([]byte(j.Body), &request) != nil {
				continue
			}
			row := map[string]any{"id": j.ID, "record_id": j.RecordID, "url": request.URL, "video": request.Video, "quality": request.Quality, "state": j.State, "created_at": j.CreatedAt, "updated_at": j.UpdatedAt, "error": redactDiagnostics(j.LastError)}
			if p, ok := progress[j.ID]; ok {
				row["progress"] = p
			}
			if rec, ok := findRecordByID(records, j.RecordID); ok {
				row["record_ready"] = len(rec.Files) > 0
				row["name"] = rec.Name
				row["source"] = vodSourceCleanupInfo(rec, j, a.store.read().Settings)
			}
			rows = append(rows, row)
			if len(rows) >= 80 {
				break
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"imports": rows})
		return true
	case r.Method == http.MethodPost && path == "/api/vod-imports":
		var request vodImportRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&request); err != nil {
			httpapi.WriteError(w, 400, "Некорректный запрос импорта")
			return true
		}
		request, id, err := validateVODRequest(request)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		request.Root = a.store.read().Settings.RecordingsDir
		if !filepath.IsAbs(request.Root) {
			httpapi.WriteError(w, 409, "Сначала укажите абсолютную папку записей в настройках")
			return true
		}
		data, _ := json.Marshal(request)
		jobID := newID()
		recordID := request.RecordID
		if recordID == "" {
			recordID = "vod_" + jobID
		}
		ok, err := a.manager.queue.Enqueue(jobs.Job{ID: jobID, Kind: jobs.ImportVOD, RecordID: recordID, Body: string(data), Priority: -3})
		if err != nil || !ok {
			httpapi.WriteError(w, 409, "Не удалось поставить импорт в очередь")
			return true
		}
		a.manager.logJobDiagnostic("info", "processing", recordID, jobID, "vod_import_queued", "Импорт %s VOD %s поставлен в очередь", id.Platform, id.ID)
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true, "id": jobID, "record_id": recordID})
		return true
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/cleanup-source"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/vod-imports/"), "/cleanup-source")
		job, err := a.manager.queue.Get(id)
		if err != nil || job.Kind != jobs.ImportVOD {
			httpapi.WriteError(w, 404, "Импорт не найден")
			return true
		}
		if job.State != jobs.Done {
			httpapi.WriteError(w, 409, "Сначала дождитесь успешного завершения импорта")
			return true
		}
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body); err != nil || !body.Confirm {
			httpapi.WriteError(w, 400, "Нужно явное подтверждение удаления исходника")
			return true
		}
		released, err := a.manager.cleanupVODSource(job)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "removed_bytes": released})
		return true
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/cancel"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/vod-imports/"), "/cancel")
		job, err := a.manager.queue.Get(id)
		if err != nil || job.Kind != jobs.ImportVOD {
			httpapi.WriteError(w, 404, "Импорт не найден")
			return true
		}
		if err = a.manager.cancelJob(id); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/retry"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/vod-imports/"), "/retry")
		job, err := a.manager.queue.Get(id)
		if err != nil || job.Kind != jobs.ImportVOD {
			httpapi.WriteError(w, 404, "Импорт не найден")
			return true
		}
		if job.State != jobs.Failed || strings.Contains(job.LastError, "Остановлено пользователем") {
			httpapi.WriteError(w, 409, "Повторить можно только неудачный импорт")
			return true
		}
		if err = a.manager.queue.Requeue(id); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	default:
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
}

func (m *Manager) runVODImport(ctx context.Context, job jobs.Job) error {
	var request vodImportRequest
	if json.Unmarshal([]byte(job.Body), &request) != nil {
		return errors.New("Некорректные сохранённые параметры импорта")
	}
	request, id, err := validateVODRequest(request)
	if err != nil {
		return err
	}
	rec, hasRecord := findRecordByID(m.store.read().Recordings, job.RecordID)
	if request.Video && !hasRecord {
		rec, err = m.nativeImportVODVideo(ctx, job, request, id)
		if err != nil {
			return err
		}
	} else if !hasRecord {
		return errors.New("Локальная запись была удалена")
	}
	// A VOD from 4.39.x may already have its MP4 registered while the job
	// failed on a later Twitch chat page. Finish the video-only retry without
	// downloading, changing, or deleting existing chat sidecars.
	if rec.ImportChatStatus == "loading" || rec.ImportChatStatus == "failed" {
		rec.ImportChatStatus = "not_requested"
		rec.ImportChatError = ""
		if err := m.store.updateRecord(rec); err != nil {
			return err
		}
	}
	return nil
}

func ensureNativeDir(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("Нужен абсолютный путь хранения")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return assertNoSymlinkDirectory(path)
}
func assertNoSymlinkDirectory(dir string) error {
	for current := filepath.Clean(dir); ; current = filepath.Dir(current) {
		st, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return errors.New("Небезопасный каталог импорта")
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}
