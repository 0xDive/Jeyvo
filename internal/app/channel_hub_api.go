package app

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// All mutations use the same local-only /api gate and strict JSON handling
// as the rest of the dashboard. Names/IDs are server-generated or validated.
func (a *API) handleChannelHub(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path == "/api/channel-groups" && r.Method == http.MethodPost {
		var payload struct {
			Name     string `json:"name"`
			ParentID string `json:"parent_id"`
		}
		if !hubDecode(w, r, &payload) {
			return true
		}
		g, err := a.store.createChannelGroup(payload.Name, payload.ParentID)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 201, map[string]any{"group": g})
		return true
	}
	if strings.HasPrefix(path, "/api/channel-groups/") {
		id := strings.TrimPrefix(path, "/api/channel-groups/")
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "папка не найдена")
			return true
		}
		switch r.Method {
		case http.MethodPatch:
			var payload struct {
				Name     string `json:"name"`
				ParentID string `json:"parent_id"`
			}
			if !hubDecode(w, r, &payload) {
				return true
			}
			g, err := a.store.updateChannelGroup(id, payload.Name, payload.ParentID)
			if err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"group": g})
		case http.MethodDelete:
			if err := a.store.deleteChannelGroup(id); err != nil {
				httpapi.WriteError(w, 409, err.Error())
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		default:
			httpapi.WriteError(w, 405, "метод не поддерживается")
		}
		return true
	}
	if path == "/api/channel-views" && r.Method == http.MethodPost {
		var payload ChannelView
		if !hubDecode(w, r, &payload) {
			return true
		}
		if payload.ID != "" {
			httpapi.WriteError(w, 400, "ID создаётся сервером")
			return true
		}
		v, err := a.store.createChannelView(payload)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 201, map[string]any{"view": v})
		return true
	}
	if strings.HasPrefix(path, "/api/channel-views/") {
		id := strings.TrimPrefix(path, "/api/channel-views/")
		if id == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 404, "представление не найдено")
			return true
		}
		if r.Method != http.MethodDelete {
			httpapi.WriteError(w, 405, "метод не поддерживается")
			return true
		}
		if err := a.store.deleteChannelView(id); err != nil {
			httpapi.WriteError(w, 404, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
		return true
	}
	if path == "/api/channels/bulk" && r.Method == http.MethodPost {
		var payload struct {
			IDs     []string `json:"ids"`
			Action  string   `json:"action"`
			GroupID string   `json:"group_id"`
		}
		if !hubDecode(w, r, &payload) {
			return true
		}
		if payload.Action == "check" {
			// A forced check is not a state change. Validate complete selection
			// before sending wake signals so invalid lists have no side effects.
			if len(payload.IDs) == 0 || len(payload.IDs) > 200 {
				httpapi.WriteError(w, 400, "выберите от 1 до 200 каналов")
				return true
			}
			all := a.store.read().Channels
			valid := make(map[string]bool, len(all))
			for _, ch := range all {
				valid[ch.ID] = ch.Enabled
			}
			unique := map[string]bool{}
			for _, id := range payload.IDs {
				if id == "" || unique[id] || !valid[id] {
					httpapi.WriteError(w, 400, "список содержит повторения, несуществующие или отключённые каналы")
					return true
				}
				unique[id] = true
			}
			queued := 0
			for _, id := range payload.IDs {
				if a.manager.forceCheck(id) {
					queued++
				}
			}
			httpapi.WriteJSON(w, 200, map[string]any{"queued": queued, "requested": len(payload.IDs)})
			return true
		}
		n, err := a.store.bulkChannels(payload.IDs, payload.Action, payload.GroupID)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		a.manager.sync()
		a.manager.logEvent("info", "Массовое управление каналами: %s (%d)", payload.Action, n)
		httpapi.WriteJSON(w, 200, map[string]any{"updated": n})
		return true
	}
	return false
}

func hubDecode(w http.ResponseWriter, r *http.Request, target any) bool {
	if strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])) != "application/json" {
		httpapi.WriteError(w, 400, "требуется Content-Type: application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		httpapi.WriteError(w, 400, "некорректный JSON или неизвестное поле")
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		httpapi.WriteError(w, 400, "лишние данные в JSON")
		return false
	} else if err.Error() != "EOF" {
		httpapi.WriteError(w, 400, "лишние данные в JSON")
		return false
	}
	return true
}
