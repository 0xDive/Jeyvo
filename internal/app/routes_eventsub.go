package app

import (
	"encoding/json"
	"net/http"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) routeEventSub(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/api/eventsub":
		if a.manager.eventsub == nil {
			httpapi.WriteError(w, 503, "EventSub не запущен")
			return true
		}
		httpapi.WriteJSON(w, 200, a.manager.eventsub.Status())
		return true
	case r.Method == "POST" && path == "/api/eventsub/connect":
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		var clientID string
		if err = json.Unmarshal(body["client_id"], &clientID); err != nil {
			httpapi.WriteError(w, 400, "укажи Client ID Twitch Developer приложения")
			return true
		}
		if a.manager.eventsub == nil {
			httpapi.WriteError(w, 503, "EventSub не запущен")
			return true
		}
		status, err := a.manager.eventsub.Begin(r.Context(), clientID)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, status)
		return true
	case r.Method == "POST" && path == "/api/eventsub/disconnect":
		if _, err := httpapi.DecodePatch(r); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if a.manager.eventsub == nil {
			httpapi.WriteError(w, 503, "EventSub не запущен")
			return true
		}
		if err := a.manager.eventsub.Disconnect(); err != nil {
			httpapi.WriteError(w, 500, "не удалось отключить EventSub")
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	}
	return false
}
