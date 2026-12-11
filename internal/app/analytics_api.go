package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func analyticsPeriod(r *http.Request, allowed map[int]bool, fallback int) (int, bool) {
	raw := r.URL.Query().Get("days")
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	return value, err == nil && allowed[value]
}

func (a *API) serveAnalytics(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/analytics/summary", "/api/analytics/export":
		days, valid := analyticsPeriod(r, map[int]bool{7: true, 30: true, 90: true}, 30)
		if !valid {
			httpapi.WriteError(w, 400, "период: 7, 30 или 90 дней")
			return
		}
		summary, err := buildAnalytics(a.store.read(), a.manager.diagnostics, time.Now(), days)
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось собрать аналитику")
			return
		}
		if r.URL.Path == "/api/analytics/export" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", "attachment; filename=jeyvo-analytics.json")
			_ = json.NewEncoder(w).Encode(summary)
		} else {
			httpapi.WriteJSON(w, 200, summary)
		}
	case "/api/analytics/calendar":
		days, valid := analyticsPeriod(r, map[int]bool{7: true, 14: true}, 7)
		if !valid {
			httpapi.WriteError(w, 400, "календарь: 7 или 14 дней")
			return
		}
		cal, err := calendarFromSchedules(a.store.read(), time.Now(), days)
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось рассчитать календарь")
			return
		}
		httpapi.WriteJSON(w, 200, cal)
	case "/api/analytics/automation":
		days, valid := analyticsPeriod(r, map[int]bool{7: true, 30: true, 90: true}, 30)
		if !valid {
			httpapi.WriteError(w, 400, "период: 7, 30 или 90 дней")
			return
		}
		offset, limit := 0, 30
		if str := r.URL.Query().Get("offset"); str != "" {
			n, err := strconv.Atoi(str)
			if err != nil || n < 0 || n > 100000 {
				httpapi.WriteError(w, 400, "offset должен быть от 0 до 100000")
				return
			}
			offset = n
		}
		if str := r.URL.Query().Get("limit"); str != "" {
			n, err := strconv.Atoi(str)
			if err != nil || n < 1 || n > 100 {
				httpapi.WriteError(w, 400, "limit должен быть от 1 до 100")
				return
			}
			limit = n
		}
		now := time.Now().UTC()
		events, err := a.manager.diagnostics.List(MonitorEventFilter{Kind: "automation", Since: now.AddDate(0, 0, -days), Until: now, Offset: offset, Limit: limit})
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось прочитать историю автоматизации")
			return
		}
		httpapi.WriteJSON(w, 200, events)
	default:
		httpapi.WriteError(w, 404, "Не найдено")
	}
}
