package app

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// API stays local-only and inherits Host/Origin/Fetch-Site checks from newHandler.
// Full restore is deliberately CLI-only while the recorder is stopped.
func (a *API) handleMediaBackups(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/backups/media") {
		return false
	}
	m := a.manager.mediaBackups
	if m == nil {
		httpapi.WriteError(w, 503, "Медиарезервирование недоступно")
		return true
	}
	switch {
	case r.URL.Path == "/api/backups/media" && r.Method == http.MethodGet:
		httpapi.WriteJSON(w, 200, m.status())
		return true
	case r.URL.Path == "/api/backups/media" && r.Method == http.MethodPut:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) == 0 {
			httpapi.WriteError(w, 400, "Ожидаются параметры медиакопий")
			return true
		}
		for field := range patch {
			switch field {
			case "repository", "enabled", "frequency", "hour", "minute", "weekday", "keep", "encrypt", "webdav_url":
			default:
				httpapi.WriteError(w, 400, "Неизвестная настройка: "+field)
				return true
			}
		}
		var policy MediaBackupPolicy
		if err := json.Unmarshal(mustMarshalMediaPatch(patch), &policy); err != nil {
			httpapi.WriteError(w, 400, "Неверные параметры медиакопий")
			return true
		}
		if len(patch) == 1 && patch["repository"] != nil { // pre-4.19 clients
			m.mu.Lock()
			previous := m.policy
			m.mu.Unlock()
			previous.Repository = policy.Repository
			policy = previous
		}
		if policy.Keep == 0 {
			policy.Keep = 7
		}
		if policy.Frequency == "" {
			policy.Frequency = "daily"
		}
		if policy.WebDAVURL != "" && !policy.Encrypt {
			httpapi.WriteError(w, 400, "WebDAV доступен только для зашифрованных медиакопий")
			return true
		}
		if err := m.updatePolicy(policy, a.store.read()); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	case r.URL.Path == "/api/backups/media/run" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 0 {
			httpapi.WriteError(w, 400, "Передайте пустой JSON {} ")
			return true
		}
		if err := m.launch(a.manager.root, a.store, ""); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true})
		return true
	case r.URL.Path == "/api/backups/media/verify" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 1 {
			httpapi.WriteError(w, 400, "Ожидается ID снимка")
			return true
		}
		var id string
		if json.Unmarshal(patch["id"], &id) != nil || !mediaSnapshotName.MatchString(id) {
			httpapi.WriteError(w, 400, "Неверный ID снимка")
			return true
		}
		m.mu.Lock()
		repo := m.policy.Repository
		m.mu.Unlock()
		if _, err := readMediaSnapshot(repo, id); err != nil {
			httpapi.WriteError(w, 404, "Снимок не найден или повреждён")
			return true
		}
		if err := m.launch(a.manager.root, a.store, id); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"ok": true})
		return true
	case r.URL.Path == "/api/backups/media/gc/preview" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 0 {
			httpapi.WriteError(w, 400, "Ожидается пустой JSON")
			return true
		}
		report, err := m.previewGarbage()
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, report)
		return true
	case r.URL.Path == "/api/backups/media/gc/apply" && r.Method == http.MethodPost:
		patch, err := httpapi.DecodePatch(r)
		if err != nil || len(patch) != 1 {
			httpapi.WriteError(w, 400, "Ожидается token")
			return true
		}
		var token string
		if json.Unmarshal(patch["token"], &token) != nil {
			httpapi.WriteError(w, 400, "Неверный token")
			return true
		}
		files, bytes, err := m.applyGarbage(token)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "files": files, "bytes": bytes})
		return true
	default:
		httpapi.WriteError(w, 405, "Метод или операция не поддерживаются")
		return true
	}
}

func mustMarshalMediaPatch(patch map[string]json.RawMessage) []byte {
	raw, _ := json.Marshal(patch)
	return raw
}
