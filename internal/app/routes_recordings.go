package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func (a *API) routeRecordings(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/api/state":
		httpapi.WriteJSON(w, 200, a.state())
		return true
	case r.Method == "GET" && path == "/api/trash":
		httpapi.WriteJSON(w, 200, map[string]any{"items": a.store.listTrash()})
		return true
	case strings.HasPrefix(path, "/api/trash/"):
		parts := strings.Split(strings.TrimPrefix(path, "/api/trash/"), "/")
		if len(parts) == 2 && parts[1] == "restore" && r.Method == http.MethodPost {
			if _, err := httpapi.DecodePatch(r); err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			if err := a.restoreTrash(parts[0]); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
			return true
		}
		if len(parts) == 1 && r.Method == http.MethodDelete {
			if _, err := httpapi.DecodePatch(r); err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			if err := a.purgeTrash(parts[0]); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
			return true
		}
		httpapi.WriteError(w, 404, "Запись корзины не найдена")
		return true
	case strings.HasPrefix(path, "/api/badges/"):
		a.serveChatBadgeImage(w, r)
		return true
	case strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/badges"):
		a.handleChatBadgeCatalog(w, r)
		return true
	case strings.HasPrefix(path, "/api/emotes/"):
		a.serveChatEmoteImage(w, r)
		return true
	case strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/emotes"):
		a.handleChatEmoteCatalog(w, r)
		return true
	case strings.HasPrefix(path, "/api/recordings/") &&
		(strings.Contains(path, "/markers") || strings.Contains(path, "/chat")):
		a.handleRecordAnnotations(w, r)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/recordings/") && strings.Count(strings.TrimPrefix(path, "/api/recordings/"), "/") == 0:
		id := strings.TrimPrefix(path, "/api/recordings/")
		state := a.store.read()
		for _, record := range state.Recordings {
			if record.ID == id {
				result := map[string]any{"record": record}
				if r.URL.Query().Get("check_files") == "1" {
					result["file_issue"] = recordingFileIssue(record, state.Settings)
					if plan, err := a.recordRemoval(state, record); err == nil {
						result["removal"] = plan
					} else {
						result["delete_error"] = err.Error()
					}
				}
				httpapi.WriteJSON(w, 200, result)
				return true
			}
		}
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/capture-timeline"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/recordings/"), "/capture-timeline")
		if strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		a.recordingCaptureTimeline(w, r, id)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/playback-info"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/recordings/"), "/playback-info")
		a.recordingPlaybackInfo(w, r, id)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/mac-compat"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/recordings/"), "/mac-compat")
		if !validSearchID(id) {
			httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
			return true
		}
		filename, err := checkedMediaSource(a.store.read(), id)
		if err != nil || (strings.ToLower(filepath.Ext(filename)) != ".mp4" && strings.ToLower(filepath.Ext(filename)) != ".mov") {
			httpapi.WriteError(w, http.StatusNotFound, "Для проверки macOS нужен один готовый MP4/MOV")
			return true
		}
		report, err := mediaverify.InspectMacCompatibility(r.Context(), filename)
		if err != nil {
			httpapi.WriteError(w, http.StatusUnprocessableEntity, err.Error())
			return true
		}
		httpapi.WriteJSON(w, http.StatusOK, report)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/variants"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/recordings/"), "/variants")
		if strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		result, err := a.recordingVariants(id)
		if err != nil {
			httpapi.WriteError(w, 404, "Варианты качества недоступны")
			return true
		}
		httpapi.WriteJSON(w, 200, result)
		return true
	case r.Method == http.MethodGet && strings.Contains(path, "/variants/") && strings.HasPrefix(path, "/api/recordings/"):
		parts := strings.Split(strings.TrimPrefix(path, "/api/recordings/"), "/")
		if len(parts) != 3 || parts[1] != "variants" {
			httpapi.WriteError(w, 404, "Вариант качества не найден")
			return true
		}
		a.serveRecordingVariant(w, r, parts[0], parts[2])
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/recordings/") && strings.HasSuffix(path, "/playback-issue"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/recordings/"), "/playback-issue")
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		file, err := a.recordingFile(id)
		if err != nil {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		if info, e := os.Lstat(file); e != nil || !info.Mode().IsRegular() {
			httpapi.WriteError(w, 409, "Видеофайл недоступен. Проверьте диск или удалите карточку из медиатеки")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var kind string
		if len(body) != 1 || json.Unmarshal(body["kind"], &kind) != nil || (kind != "media_error" && kind != "seek_mismatch") {
			httpapi.WriteError(w, 400, "Неизвестная ошибка воспроизведения")
			return true
		}
		// A broken range request in the browser is diagnostic evidence, not
		// proof of a corrupt file. Record it and queue a real seek check.
		a.playbackIssueMu.Lock()
		if a.playbackIssues == nil {
			a.playbackIssues = make(map[string]time.Time)
		}
		last := a.playbackIssues[id]
		if len(a.playbackIssues) > 1000 {
			a.playbackIssues = make(map[string]time.Time)
		}
		if time.Since(last) < 10*time.Minute {
			a.playbackIssueMu.Unlock()
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "already_reported": true})
			return true
		}
		a.playbackIssues[id] = time.Now()
		a.playbackIssueMu.Unlock()
		a.manager.logDiagnostic("warning", "processing", "", id, "browser_playback_issue", "Браузер сообщил о сбое воспроизведения (%s); запускается проверка реальной перемотки", kind)
		if err := a.queueVerification(id, "fast"); err != nil {
			a.manager.logDiagnostic("warning", "processing", "", id, "browser_verify_queue_failed", "Не удалось автоматически поставить проверку воспроизведения в очередь: %s", shortError(err))
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/recordings/") && (strings.HasSuffix(path, "/verify") || strings.HasSuffix(path, "/recover") || strings.HasSuffix(path, "/transcode")):
		parts := strings.Split(strings.TrimPrefix(path, "/api/recordings/"), "/")
		if len(parts) != 2 {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if parts[1] == "transcode" {
			if len(body) != 4 {
				httpapi.WriteError(w, 400, "Укажите кодек, качество, CRF/CQ и потоки CPU")
				return true
			}
			var request transcodeRequest
			parsed, _ := json.Marshal(body)
			if json.Unmarshal(parsed, &request) != nil {
				httpapi.WriteError(w, 400, "Неверные параметры кодирования")
				return true
			}
			if err := a.queueTranscode(parts[0], request); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
		} else if parts[1] == "verify" {
			var mode string
			if len(body) != 1 || json.Unmarshal(body["mode"], &mode) != nil {
				httpapi.WriteError(w, 400, "Выберите тип проверки")
				return true
			}
			if err := a.queueVerification(parts[0], mode); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
		} else {
			var encoder, vod string
			options := encodeOptions{Profile: EncodeBalanced}
			if len(body) < 1 || len(body) > 4 || json.Unmarshal(body["encoder"], &encoder) != nil {
				httpapi.WriteError(w, 400, "Выберите способ восстановления")
				return true
			}
			for key, val := range body {
				switch key {
				case "encoder":
				case "vod":
					if json.Unmarshal(val, &vod) != nil || strings.TrimSpace(vod) == "" {
						httpapi.WriteError(w, 400, "Укажите Twitch VOD или автопоиск")
						return true
					}
				case "profile":
					if json.Unmarshal(val, &options.Profile) != nil {
						httpapi.WriteError(w, 400, "Неверный профиль кодирования")
						return true
					}
				case "hardware_decode":
					if json.Unmarshal(val, &options.HardwareDecode) != nil {
						httpapi.WriteError(w, 400, "Неверное значение аппаратного декодирования")
						return true
					}
				default:
					httpapi.WriteError(w, 400, "Неизвестное поле восстановления")
					return true
				}
			}
			if err := a.queueRepair(parts[0], encoder, vod, options); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true})
		return true
	case strings.HasPrefix(path, "/api/recordings/") && (strings.HasSuffix(path, "/thumbnail-sheet") || strings.HasSuffix(path, "/thumbnail-sheet.jpg")):
		rel := strings.TrimPrefix(path, "/api/recordings/")
		segments := strings.Split(rel, "/")
		if len(segments) != 2 || segments[0] == "" {
			httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
			return true
		}
		a.recordingThumbnailSheet(w, r, segments[0], segments[1] == "thumbnail-sheet.jpg")
		return true
	case strings.HasPrefix(path, "/api/recordings/") && (strings.HasSuffix(path, "/video") || strings.HasSuffix(path, "/reveal") || strings.HasSuffix(path, "/poster") || strings.HasSuffix(path, "/thumbnail")):
		rel := strings.TrimPrefix(path, "/api/recordings/")
		segments := strings.Split(rel, "/")
		if len(segments) != 2 {
			httpapi.WriteError(w, 404, "Видео не найдено")
			return true
		}
		a.recordingAction(w, r, segments[0], segments[1])
		return true
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/recordings/"):
		id := strings.TrimPrefix(path, "/api/recordings/")
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var mode, token string
		if raw, ok := body["token"]; ok {
			if json.Unmarshal(raw, &token) != nil || token == "" {
				httpapi.WriteError(w, 400, "Неверное подтверждение")
				return true
			}
			delete(body, "token")
		}
		if len(body) != 1 || json.Unmarshal(body["mode"], &mode) != nil || (mode != "history" && mode != "disk" && mode != "trash") {
			httpapi.WriteError(w, 400, "Выберите удаление из списка или с диска")
			return true
		}
		message, err := a.deleteRecording(id, mode, token)
		if err != nil {
			// A missing index entry is a 404. A wrapped path error means
			// the recording still exists and needs an explicit history delete.
			if err == os.ErrNotExist {
				httpapi.WriteError(w, 404, "Запись не найдена")
			} else if errors.Is(err, os.ErrNotExist) {
				httpapi.WriteError(w, 409, "Файл или папка недоступны. Проверьте диск и обновите список")
			} else {
				httpapi.WriteError(w, 409, err.Error())
			}
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "message": message})
		return true
	case r.Method == "GET" && path == "/api/recordings":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		records, total := a.store.recordsPageFiltered(limit, offset, r.URL.Query().Get("q"), r.URL.Query().Get("status"), r.URL.Query().Get("channel"), r.URL.Query().Get("verified"))
		for i := range records {
			if !issueDismissed(records[i]) {
				records[i].DismissedIssue = ""
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"records": records, "total": total, "limit": minInt(200, maxInt(limit, 1)), "offset": maxInt(offset, 0)})
		return true
	}
	return false
}
