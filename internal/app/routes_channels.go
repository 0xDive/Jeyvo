package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/recorder"
)

func (a *API) routeChannels(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == "POST" && path == "/api/channels":
		patch, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		ch := Channel{ID: newID(), Quality: "best", Enabled: true}
		for k, v := range patch {
			switch k {
			case "url":
				err = json.Unmarshal(v, &ch.URL)
			case "name":
				err = json.Unmarshal(v, &ch.Name)
			case "quality":
				err = json.Unmarshal(v, &ch.Quality)
			case "group_id":
				err = json.Unmarshal(v, &ch.GroupID)
			case "enabled":
				err = json.Unmarshal(v, &ch.Enabled)
			case "profile":
				err = json.Unmarshal(v, &ch.Profile)
			case "automation":
				err = recorder.Decode(v, &ch.Automation)
			default:
				err = fmt.Errorf("неизвестное поле %q", k)
			}
			if err != nil {
				httpapi.WriteError(w, 400, "некорректное поле "+k)
				return true
			}
		}
		ch.URL = strings.TrimSpace(ch.URL)
		ch.Name = strings.TrimSpace(ch.Name)
		if ch.Name == "" {
			ch.Name = guessName(ch.URL)
		}
		if err = validateChannel(ch); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if err = a.store.addChannel(ch); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		a.manager.sync()
		a.manager.logEvent("info", "Канал добавлен: %s", ch.Name)
		httpapi.WriteJSON(w, 201, map[string]any{"channel": ch})
		return true
	}
	rest := strings.TrimPrefix(path, "/api/channels/")
	if rest != path && rest != "" {
		parts := strings.Split(rest, "/")
		id := parts[0]
		switch {
		case len(parts) == 1 && r.Method == "PATCH":
			patch, err := httpapi.DecodePatch(r)
			if err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			ch, err := a.store.patchChannel(id, patch)
			if err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			a.manager.sync()
			httpapi.WriteJSON(w, 200, map[string]any{"channel": ch})
			return true
		case len(parts) == 1 && r.Method == "DELETE":
			if err := a.store.deleteChannel(id); err != nil {
				httpapi.WriteError(w, 404, err.Error())
				return true
			}
			a.manager.sync()
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
			return true
		case len(parts) == 2 && parts[1] == "check" && r.Method == "POST":
			if _, err := httpapi.DecodePatch(r); err != nil {
				httpapi.WriteError(w, 400, err.Error())
				return true
			}
			if !a.manager.forceCheck(id) {
				httpapi.WriteError(w, 404, "Канал не найден или выключен")
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"ok": true})
			return true
		}
	}
	return false
}
