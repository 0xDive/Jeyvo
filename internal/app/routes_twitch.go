package app

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) routeTwitch(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "POST" && path == "/api/twitch/extension/pair":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Twitch недоступен")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		code, err := a.auth.NewPairingCode()
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось создать код")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"code": code, "expires_in": 300})
		return true
	case r.Method == "GET" && path == "/api/twitch/session":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Сессии Twitch недоступны")
			return true
		}
		httpapi.WriteJSON(w, 200, a.auth.Status())
		return true
	case r.Method == "POST" && path == "/api/twitch/login":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Сессии Twitch недоступны")
			return true
		}
		patch, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		browser := "auto"
		if raw, ok := patch["browser"]; ok {
			if json.Unmarshal(raw, &browser) != nil || !supportedTwitchBrowser(browser) {
				httpapi.WriteError(w, 400, "Неверный браузер для входа")
				return true
			}
		}
		status, err := a.auth.StartBrowserLogin(filepath.Dir(a.auth.file), browser)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, status)
		return true
	case r.Method == "POST" && path == "/api/twitch/login/cancel":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Сессии Twitch недоступны")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		a.auth.CancelLogin()
		httpapi.WriteJSON(w, 200, a.auth.Status())
		return true
	case r.Method == "POST" && path == "/api/twitch/import":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Сессии Twitch недоступны")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if len(body) != 1 || body["token"] == nil {
			httpapi.WriteError(w, 400, "передайте токен браузерной сессии")
			return true
		}
		var token string
		if json.Unmarshal(body["token"], &token) != nil {
			httpapi.WriteError(w, 400, "неверный токен")
			return true
		}
		result, err := a.auth.Import(r.Context(), token)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		a.manager.logEvent("info", "Подключён аккаунт Twitch: %s", result.Login)
		httpapi.WriteJSON(w, 200, result)
		return true
	case r.Method == "POST" && path == "/api/twitch/integrity/refresh":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Twitch недоступен")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		// Default to the connected account's name. No secret is ever sent back.
		channel := normalizeIntegrityChannel(a.auth.Status().Login)
		if err := a.auth.startIntegrityRefresh(a.manager.root, channel); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"started": true})
		return true
	case r.Method == "POST" && path == "/api/twitch/logout":
		if a.auth == nil {
			httpapi.WriteError(w, 503, "Сессии Twitch недоступны")
			return true
		}
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if err := a.auth.Disconnect(); err != nil {
			httpapi.WriteError(w, 500, "Не удалось удалить локальную сессию Twitch")
			return true
		}
		a.manager.logEvent("info", "Аккаунт Twitch отключён")
		httpapi.WriteJSON(w, 200, a.auth.Status())
		return true
	case r.Method == "GET" && path == "/api/video/capabilities":
		httpapi.WriteJSON(w, 200, a.videoCapabilities(r.URL.Query().Get("refresh") == "1"))
		return true
	case r.Method == "GET" && path == "/api/system":
		httpapi.WriteJSON(w, 200, a.manager.metrics.Snapshot(a.manager))
		return true
	case r.Method == "GET" && path == "/api/system/gpu":
		httpapi.WriteJSON(w, 200, queryGPU(r.Context()))
		return true
	case r.Method == "GET" && path == "/api/health":
		d := a.store.read()
		m := a.manager.statuses()
		active := 0
		for _, s := range m {
			if s.State == "recording" {
				active++
			}
		}
		data := map[string]any{"status": "ok", "version": version, "channels": len(d.Channels), "recording": active, "time": time.Now()}
		if free, err := availableDiskSpace(d.Settings.RecordingsDir); err == nil {
			data["disk_free_bytes"] = free
		}
		httpapi.WriteJSON(w, 200, data)
		return true
	}
	return false
}
