package app

import (
	"encoding/json"
	"net/http"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) routeSettings(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/api/access/activity":
		if a.remote {
			httpapi.WriteError(w, 403, "История удалённых подключений доступна только локально")
			return true
		}
		httpapi.WriteJSON(w, 200, a.store.accessAudit.summary())
		return true
	case r.Method == http.MethodPost && path == "/api/access/key/rotate":
		if a.remote {
			httpapi.WriteError(w, 403, "Доступно только локально")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		key, err := a.store.rotateRemoteAccessKey()
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось сохранить ключ удалённого доступа")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"key": key})
		return true
	case r.Method == http.MethodPost && path == "/api/access/key/revoke":
		if a.remote {
			httpapi.WriteError(w, 403, "Доступно только локально")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if err := a.store.revokeRemoteAccessKey(); err != nil {
			httpapi.WriteError(w, 500, "Не удалось отключить удалённый доступ")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "settings": a.store.remoteSettings()})
		return true
	case r.Method == "PATCH" && path == "/api/settings":
		patch, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if a.remote {
			// Remote users may edit recording settings, but cannot change their
			// own access policy. The form submits unchanged access fields too.
			current := a.store.remoteSettings()
			for key, value := range map[string]any{
				"remote_access_mode":   current.RemoteAccessMode,
				"remote_access_origin": current.RemoteAccessOrigin,
				"remote_access_port":   current.RemoteAccessPort,
				"remote_tailscale_ip":  current.RemoteTailscaleIP,
			} {
				if raw, ok := patch[key]; ok {
					actual, _ := json.Marshal(value)
					if !json.Valid(raw) || string(raw) != string(actual) {
						httpapi.WriteError(w, 403, "Сетевой режим меняется только с локального компьютера")
						return true
					}
					delete(patch, key)
				}
			}
		}
		settings, err := a.store.patchSettings(patch)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		a.manager.sync()
		settings.RemoteAccessKeySet = a.store.hasRemoteAccessKey()
		httpapi.WriteJSON(w, 200, map[string]any{"settings": settings, "web_access": a.store.remoteAccessStatus()})
		return true
	case r.Method == "GET" && path == "/api/alerts":
		httpapi.WriteJSON(w, 200, map[string]any{"recent": a.manager.alerts.snapshot(a.manager.queue), "rules": a.store.read().Settings.NotificationRules})
		return true
	case r.Method == "POST" && path == "/api/telegram/test":
		_, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		conf := a.store.read().Settings
		err = sendTelegram(r.Context(), a.client, conf, "✅ Jeyvo: тестовое уведомление доставлено")
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "message": "Telegram получил тестовое уведомление"})
		return true
	}
	return false
}
