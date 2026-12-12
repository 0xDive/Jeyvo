package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// All annotation endpoints are scoped to a registered recording ID, not a
// browser-supplied file path. Sidecar mutation is serialized with trash/delete.
func (a *API) handleRecordAnnotations(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/recordings/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || strings.ContainsAny(parts[0], "\\\x00") ||
		(parts[1] != "markers" && parts[1] != "chat") || (len(parts) == 3 && parts[2] == "") {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	var rec Record
	found := false
	for _, candidate := range a.store.read().Recordings {
		if candidate.ID == parts[0] {
			rec = candidate
			found = true
			break
		}
	}
	if !found {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	if parts[1] == "chat" {
		if len(parts) == 3 && parts[2] == "sync" {
			switch r.Method {
			case http.MethodGet:
				value, err := readChatSync(rec)
				if err != nil {
					httpapi.WriteError(w, 409, "Не удалось прочитать смещение чата")
					return
				}
				httpapi.WriteJSON(w, 200, value)
			case http.MethodPost:
				body, err := httpapi.DecodePatch(r)
				if err != nil {
					httpapi.WriteError(w, 400, err.Error())
					return
				}
				if len(body) != 1 {
					httpapi.WriteError(w, 400, "Укажите offset_seconds")
					return
				}
				raw, ok := body["offset_seconds"]
				if !ok {
					httpapi.WriteError(w, 400, "Укажите offset_seconds")
					return
				}
				seconds, parseErr := strconv.Atoi(string(raw))
				if parseErr != nil || seconds < -maxChatSyncSeconds || seconds > maxChatSyncSeconds {
					httpapi.WriteError(w, 400, "Смещение должно быть целым числом в пределах шести часов")
					return
				}
				a.store.actionsMu.Lock()
				value, err := writeChatSync(rec, seconds)
				a.store.actionsMu.Unlock()
				if err != nil {
					httpapi.WriteError(w, 409, "Не удалось сохранить смещение чата")
					return
				}
				httpapi.WriteJSON(w, 200, value)
			default:
				httpapi.WriteError(w, 405, "Метод не поддерживается")
			}
			return
		}
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return
		}
		if len(parts) == 3 {
			switch parts[2] {
			case "export":
				exportRecordChat(w, r, rec)
			case "summary":
				summary, err := recordChatSummary(rec)
				if err != nil {
					httpapi.WriteError(w, 409, "Не удалось прочитать статистику чата")
					return
				}
				httpapi.WriteJSON(w, 200, summary)
			case "window":
				second, err := strconv.ParseFloat(r.URL.Query().Get("at"), 64)
				if err != nil {
					httpapi.WriteError(w, 400, "Неверный таймкод")
					return
				}
				window, err := recordChatWindow(rec, second)
				if err != nil {
					httpapi.WriteError(w, 400, err.Error())
					return
				}
				httpapi.WriteJSON(w, 200, window)
			default:
				httpapi.WriteError(w, 404, "Архив не найден")
			}
			return
		}
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			var err error
			offset, err = strconv.Atoi(raw)
			if err != nil {
				httpapi.WriteError(w, 400, "Неверное смещение")
				return
			}
		}
		limit := 100
		if raw := r.URL.Query().Get("limit"); raw != "" {
			var err error
			limit, err = strconv.Atoi(raw)
			if err != nil {
				httpapi.WriteError(w, 400, "Неверный размер страницы")
				return
			}
		}
		page, err := readFilteredChatPage(rec, offset, limit, r.URL.Query().Get("q"), r.URL.Query().Get("author"))
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		httpapi.WriteJSON(w, 200, page)
		return
	}
	if len(parts) == 3 && parts[2] == "export" {
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return
		}
		markers, err := listRecordMarkers(rec)
		if err != nil {
			httpapi.WriteError(w, 409, "Невозможно прочитать маркеры")
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="jeyvo-markers.json"`)
		httpapi.WriteJSON(w, 200, map[string]any{"markers": markers})
		return
	}
	if len(parts) == 2 {
		if r.Method == http.MethodGet {
			markers, err := listRecordMarkers(rec)
			if err != nil {
				httpapi.WriteError(w, 409, "Невозможно прочитать маркеры")
				return
			}
			httpapi.WriteJSON(w, 200, map[string]any{"markers": markers})
			return
		}
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		if len(body) < 1 || len(body) > 2 {
			httpapi.WriteError(w, 400, "Неверные параметры маркера")
			return
		}
		var label string
		if err := json.Unmarshal(body["label"], &label); err != nil {
			httpapi.WriteError(w, 400, "Укажите название маркера")
			return
		}
		seconds := rec.DurationSeconds
		if seconds < 0 {
			seconds = 0
		}
		if raw, ok := body["at_seconds"]; ok {
			if err := json.Unmarshal(raw, &seconds); err != nil {
				httpapi.WriteError(w, 400, "Неверное время маркера")
				return
			}
		}
		a.store.actionsMu.Lock()
		marker, err := addRecordMarker(rec, label, seconds)
		a.store.actionsMu.Unlock()
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		httpapi.WriteJSON(w, 201, map[string]any{"marker": marker})
		return
	}
	// /markers/{id} only supports edit or delete; path traversal is impossible
	// because IDs are compared with stored marker IDs, never joined to paths.
	markerID := parts[2]
	if r.Method != http.MethodPatch && r.Method != http.MethodDelete {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	body, err := httpapi.DecodePatch(r)
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodDelete {
		if len(body) != 0 {
			httpapi.WriteError(w, 400, "Для удаления передай пустой объект")
			return
		}
		a.store.actionsMu.Lock()
		err := deleteRecordMarker(rec, markerID)
		a.store.actionsMu.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			httpapi.WriteError(w, 404, "Маркер не найден")
			return
		}
		if err != nil {
			httpapi.WriteError(w, 409, "Невозможно удалить маркер")
			return
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if len(body) == 0 || len(body) > 2 {
		httpapi.WriteError(w, 400, "Неверные параметры маркера")
		return
	}
	var label *string
	var seconds *float64
	for k, raw := range body {
		switch k {
		case "label":
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				httpapi.WriteError(w, 400, "Неверное название маркера")
				return
			}
			label = &value
		case "at_seconds":
			var value float64
			if err := json.Unmarshal(raw, &value); err != nil {
				httpapi.WriteError(w, 400, "Неверное время маркера")
				return
			}
			seconds = &value
		default:
			httpapi.WriteError(w, 400, "Неизвестный параметр маркера")
			return
		}
	}
	a.store.actionsMu.Lock()
	marker, err := updateRecordMarker(rec, markerID, label, seconds)
	a.store.actionsMu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		httpapi.WriteError(w, 404, "Маркер не найден")
		return
	}
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"marker": marker})
}

func exportRecordChat(w http.ResponseWriter, r *http.Request, rec Record) {
	if !filepath.IsAbs(rec.ChatFile) || rec.OutputStem == "" || rec.ChatFile != rec.OutputStem+".chat.jsonl" {
		httpapi.WriteError(w, 404, "Архив чата не найден")
		return
	}
	// Reject symlinks and directory entries before streaming potentially
	// sensitive local chat files. Source video paths never come from the URL.
	info, err := os.Lstat(rec.ChatFile)
	if err != nil || !info.Mode().IsRegular() {
		httpapi.WriteError(w, 404, "Архив чата не найден")
		return
	}
	f, err := os.Open(rec.ChatFile)
	if err != nil {
		httpapi.WriteError(w, 404, "Архив чата недоступен")
		return
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		httpapi.WriteError(w, 404, "Архив чата недоступен")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="jeyvo-chat.jsonl"`)
	http.ServeContent(w, r, "jeyvo-chat.jsonl", openedInfo.ModTime(), f)
}
