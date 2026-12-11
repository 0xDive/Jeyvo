package app

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) handleBackupAutomation(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/backups/automation") {
		return false
	}
	service := a.manager.backups
	if service == nil || service.initErr != nil {
		httpapi.WriteError(w, 503, "Расписание резервных копий недоступно")
		return true
	}
	switch {
	case path == "/api/backups/automation" && r.Method == http.MethodGet:
		archives, err := service.list()
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось прочитать архивы: "+redactDiagnostics(err.Error()))
			return true
		}
		state := service.snapshot()
		busy, action := service.runStatus()
		httpapi.WriteJSON(w, 200, map[string]any{"policy": state.Policy, "busy": busy, "action": action, "last_slot": state.LastSlot, "last_slot_status": state.LastSlotStatus, "slot_attempts": state.SlotAttempts, "last_attempt": state.LastAttempt, "last_success": state.LastSuccess, "last_error": state.LastError, "recent": state.Recent, "archives": archives, "timezone": time.Now().Location().String(), "key_ready": backupKeyReady(), "webdav_credentials_ready": os.Getenv("JEYVO_BACKUP_WEBDAV_USER") != "" && os.Getenv("JEYVO_BACKUP_WEBDAV_PASSWORD") != ""})
		return true
	case path == "/api/backups/automation" && r.Method == http.MethodPut:
		if strings.SplitN(strings.ToLower(r.Header.Get("Content-Type")), ";", 2)[0] != "application/json" {
			httpapi.WriteError(w, 415, "Нужен application/json")
			return true
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			httpapi.WriteError(w, 413, "Слишком большой запрос")
			return true
		}
		var policy BackupPolicy
		if err = strictBackupJSON(raw, &policy); err != nil {
			httpapi.WriteError(w, 400, "Неверный JSON параметров")
			return true
		}
		if err = service.updatePolicy(policy); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "policy": policy})
		return true
	case path == "/api/backups/automation/run" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 0 {
			httpapi.WriteError(w, 400, "Передайте пустой JSON-объект {}")
			return true
		}
		if err = service.enqueue("manual", ""); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true, "message": "Ручная резервная копия поставлена в очередь"})
		return true
	case path == "/api/backups/automation/verify" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 1 {
			httpapi.WriteError(w, 400, "Укажите имя архива")
			return true
		}
		var name string
		if err = json.Unmarshal(patch["name"], &name); err != nil || !backupArchiveName.MatchString(name) {
			httpapi.WriteError(w, 400, "Некорректное имя архива")
			return true
		}
		// Refuse unknown files before putting anything into the worker queue.
		f, _, err := service.archiveFile(name)
		if err != nil {
			httpapi.WriteError(w, 404, "Архив недоступен")
			return true
		}
		_ = f.Close()
		if err = service.enqueue("verify", name); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true, "message": "Проверка и пробное восстановление запущены"})
		return true
	case path == "/api/backups/automation/download" && r.Method == http.MethodGet:
		name := r.URL.Query().Get("name")
		f, info, err := service.archiveFile(name)
		if err != nil {
			httpapi.WriteError(w, 404, "Архив недоступен")
			return true
		}
		defer f.Close()
		if strings.HasSuffix(name, ".jvbak") {
			w.Header().Set("Content-Type", "application/octet-stream")
		} else {
			w.Header().Set("Content-Type", "application/zip")
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeContent(w, r, name, info.ModTime(), f)
		return true
	case path == "/api/backups/automation" || strings.HasPrefix(path, "/api/backups/automation/"):
		httpapi.WriteError(w, 405, "Метод или операция не поддерживаются")
		return true
	default:
		return false
	}
}
