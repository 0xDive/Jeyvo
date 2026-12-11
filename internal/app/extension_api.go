package app

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// This is the sole cross-origin API exception. Browser extensions receive a
// narrow permission to POST a Twitch session ONLY after the user generates a
// 256-bit one-time code on the loopback dashboard. They cannot read settings.
func extensionOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "moz-extension" || u.Scheme == "chrome-extension") && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Path == "" && u.Fragment == ""
}
func extensionLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	u, err := url.Parse("http://" + r.Host)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
func (a *API) handleExtension(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if !extensionOrigin(origin) || !extensionLoopback(r) {
		httpapi.WriteError(w, http.StatusForbidden, "Запрос отклонён")
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	if a.auth == nil {
		httpapi.WriteError(w, 503, "Twitch недоступен")
		return
	}
	if strings.ToLower(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]) != "application/json" {
		httpapi.WriteError(w, 415, "Требуется JSON")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 4096)
	var payload struct {
		Code  string `json:"code"`
		Token string `json:"token"`
	}
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		httpapi.WriteError(w, 400, "Неверный запрос")
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		httpapi.WriteError(w, 400, "Лишние данные")
		return
	}
	if !a.auth.ConsumePairingCode(payload.Code) {
		httpapi.WriteError(w, 403, "Код недействителен или истёк")
		return
	}
	status, err := a.auth.Import(r.Context(), payload.Token)
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return
	}
	a.manager.logEvent("info", "Аккаунт Twitch подключён через расширение: %s", status.Login)
	httpapi.WriteJSON(w, 200, map[string]any{"connected": true, "login": status.Login})
}
