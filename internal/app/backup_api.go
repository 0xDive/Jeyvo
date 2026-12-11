package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

type pendingBackup struct {
	token  string
	until  time.Time
	backup portableBackup
}

func (a *API) handleBackups(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/backups") {
		return false
	}
	if a.handleMediaBackups(w, r) {
		return true
	}
	if a.handleBackupAutomation(w, r) {
		return true
	}
	switch {
	case path == "/api/backups/export" && r.Method == http.MethodGet:
		// This snapshot includes the FULL recording catalog, not media bytes.
		// All credentials are omitted; raw channel URLs may still be sensitive.
		snapshot := snapshotForBackup(a.store)
		if err := validatedBackupState(&snapshot); err != nil {
			httpapi.WriteError(w, 409, "Не удалось подготовить резервную копию: "+err.Error())
			return true
		}
		encrypted := r.URL.Query().Get("encrypted") == "1"
		if encrypted {
			pass, e := backupPassphrase()
			if e != nil {
				httpapi.WriteError(w, 409, "Шифрование недоступно: "+e.Error())
				return true
			}
			var plain bytes.Buffer
			if _, e = createBackupZip(&plain, snapshot); e != nil {
				httpapi.WriteError(w, 409, "Не удалось создать ZIP")
				return true
			}
			sealed, e := encryptBackupZIP(plain.Bytes(), pass)
			data := plain.Bytes()
			for i := range data {
				data[i] = 0
			}
			if e != nil {
				httpapi.WriteError(w, 500, "Не удалось зашифровать резервную копию")
				return true
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="jeyvo-metadata-backup.jvbak"`)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(sealed)
			return true
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="jeyvo-metadata-backup.zip"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if _, err := createBackupZip(w, snapshot); err != nil {
			// Response may already have started; writing an error body would
			// corrupt the download. The client validates checksum on import.
			a.manager.logEvent("error", "Создание резервной копии: %s", err)
		}
		return true
	case path == "/api/backups/preview" && r.Method == http.MethodPost:
		if r.Header.Get("Content-Type") != "application/zip" && r.Header.Get("Content-Type") != "application/octet-stream" {
			httpapi.WriteError(w, 415, "загрузите ZIP как application/zip")
			return true
		}
		if r.ContentLength > backupMaxSealed {
			httpapi.WriteError(w, 413, "ZIP превышает 80 МиБ")
			return true
		}
		content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, backupMaxSealed+1))
		if err != nil {
			httpapi.WriteError(w, 413, "ZIP превышает 80 МиБ или недоступен")
			return true
		}
		validated, err := parseAnyBackup(content)
		if err != nil {
			httpapi.WriteError(w, 400, fmt.Sprintf("Резервная копия не прошла проверку: %v", err))
			return true
		}
		a.backupMu.Lock()
		id := newID() + newID()
		a.backupPending = &pendingBackup{token: id, until: time.Now().Add(10 * time.Minute), backup: validated}
		a.backupMu.Unlock()
		httpapi.WriteJSON(w, 200, map[string]any{
			"token": id, "manifest": validated.Manifest,
			"current_channels": len(a.store.read().Channels),
			"live_scope":       "settings_only",
			"message":          "Импорт настроек заменит каналы, папки, виды, расписания и правила. Медиа, история, текущая папка записей и учётные данные останутся без изменений. Для восстановления истории остановите приложение и используйте --backup-restore.",
		})
		return true
	case path == "/api/backups/apply" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if len(patch) != 1 {
			httpapi.WriteError(w, 400, "ожидается только token")
			return true
		}
		var token string
		value, exists := patch["token"]
		if !exists || json.Unmarshal(value, &token) != nil || len(token) != 32 {
			httpapi.WriteError(w, 400, "некорректный токен")
			return true
		}
		a.backupMu.Lock()
		pending := a.backupPending
		if pending == nil || pending.token != token || time.Now().After(pending.until) {
			a.backupMu.Unlock()
			httpapi.WriteError(w, 409, "предварительный просмотр устарел; загрузите архив снова")
			return true
		}
		a.backupPending = nil // consume before applying (one-time)
		a.backupMu.Unlock()
		active, _ := a.manager.captureGate.Counts()
		if active > 0 {
			httpapi.WriteError(w, 409, "остановите активные записи перед импортом; повторите предпросмотр")
			return true
		}
		for _, runtime := range a.manager.statuses() {
			switch runtime.State {
			case "recording", "ads", "connecting", "reconnecting", "finalizing":
				httpapi.WriteError(w, 409, "остановите активные записи перед импортом; повторите предпросмотр")
				return true
			}
		}
		if err := a.store.restoreBackupSettings(pending.backup.State); err != nil {
			httpapi.WriteError(w, 409, "импорт не выполнен: "+err.Error())
			return true
		}
		a.manager.sync()
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "channels": len(pending.backup.State.Channels), "message": "Настройки восстановлены. История записей и медиа не менялись."})
		return true
	case path == "/api/backups/export" || path == "/api/backups/preview" || path == "/api/backups/apply":
		httpapi.WriteError(w, 405, "неподдерживаемый метод")
		return true
	default:
		httpapi.WriteError(w, 404, "раздел резервных копий не найден")
		return true
	}
}
