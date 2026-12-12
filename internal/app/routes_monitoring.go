package app

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) routeMonitoring(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "GET" && strings.HasPrefix(path, "/api/monitor/"):
		a.serveMonitor(w, r)
		return true
	case r.Method == "GET" && strings.HasPrefix(path, "/api/analytics/"):
		a.serveAnalytics(w, r)
		return true
	case r.Method == http.MethodPost && (path == "/api/storage/removal/preview" || path == "/api/storage/removal/execute"):
		a.handleStorageRemoval(w, r)
		return true
	case r.Method == http.MethodGet && path == "/api/storage/scan":
		inventory, err := a.manager.scanStorage(r.Context())
		if err != nil {
			httpapi.WriteError(w, 503, "Не удалось просканировать хранилище: "+err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, inventory)
		return true
	case r.Method == http.MethodPost && path == "/api/storage/unverified/preview":
		body, err := httpapi.DecodePatch(r)
		var relative string
		if err != nil || len(body) != 1 || json.Unmarshal(body["path"], &relative) != nil {
			httpapi.WriteError(w, 400, "Нужен относительный путь диагностического MP4")
			return true
		}
		preview, err := a.manager.previewUnverifiedDiscard(relative)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, preview)
		return true
	case r.Method == http.MethodPost && path == "/api/storage/unverified/discard":
		body, err := httpapi.DecodePatch(r)
		var token string
		if err != nil || len(body) != 1 || json.Unmarshal(body["token"], &token) != nil || len(token) != 48 {
			httpapi.WriteError(w, 400, "Нужно одноразовое подтверждение")
			return true
		}
		relative, err := a.manager.discardUnverified(token)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]string{"removed": relative})
		return true
	case r.Method == http.MethodPost && path == "/api/storage/verify":
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var mode string
		var limit int
		if len(body) != 2 || json.Unmarshal(body["mode"], &mode) != nil || json.Unmarshal(body["limit"], &limit) != nil {
			httpapi.WriteError(w, 400, "Укажите режим проверки и лимит до 20 записей")
			return true
		}
		queued, skipped, err := a.queueStorageVerifications(mode, limit)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"queued": queued, "skipped": skipped})
		return true
	case r.Method == http.MethodPost && path == "/api/storage/cleanup/preview":
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 0 {
			httpapi.WriteError(w, 400, "Передайте пустой JSON-объект")
			return true
		}
		preview, err := a.manager.previewStorageCleanup(r.Context())
		if err != nil {
			httpapi.WriteError(w, 409, "Предварительная проверка не удалась: "+err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, preview)
		return true
	case r.Method == http.MethodPost && path == "/api/storage/cleanup":
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var token string
		if len(body) != 1 || json.Unmarshal(body["token"], &token) != nil || len(token) != 48 {
			httpapi.WriteError(w, 400, "Нужен действующий токен предварительного просмотра")
			return true
		}
		result, err := a.manager.executeStorageCleanup(token)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, result)
		return true
	}
	return false
}
