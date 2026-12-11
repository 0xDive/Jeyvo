// Package httpapi implements the shared, application-agnostic HTTP boundary:
// local access policy, security headers, JSON request validation and replies.
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const MaxPatchBytes int64 = 64 * 1024

// LocalRequest prevents access via non-loopback peers, DNS rebinding and
// cross-site browser requests. Reverse proxies must use the separately
// authenticated remote listener, not this local-only policy.
func LocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	parsed, err := url.Parse("http://" + r.Host)
	if err != nil {
		return false
	}
	peerHost := strings.ToLower(parsed.Hostname())
	if peerHost != "localhost" && peerHost != "127.0.0.1" && peerHost != "::1" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		ou, err := url.Parse(origin)
		if err != nil || ou.Scheme != "http" || !strings.EqualFold(ou.Host, r.Host) {
			return false
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	return true
}

// WriteJSON and WriteError retain the API's existing response schema.
func WriteJSON(w http.ResponseWriter, status int, obj any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(obj)
}

func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]any{"error": message})
}

// DecodePatch reads exactly one non-null JSON object. The limit is enforced
// for streaming requests as well as for requests with Content-Length.
func DecodePatch(r *http.Request) (map[string]json.RawMessage, error) {
	if strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])) != "application/json" {
		return nil, errors.New("требуется Content-Type: application/json")
	}
	if r.ContentLength > MaxPatchBytes {
		return nil, errors.New("тело запроса слишком большое")
	}
	var out map[string]json.RawMessage
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, MaxPatchBytes))
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("ошибка JSON")
	}
	if out == nil {
		return nil, errors.New("передайте JSON-объект")
	}
	var second any
	if err := dec.Decode(&second); err != io.EOF {
		return nil, errors.New("лишние или повреждённые JSON данные")
	}
	return out, nil
}

const contentSecurityPolicy = "default-src 'none'; script-src 'self' https://cdn.jsdelivr.net/npm/hls.js@1.7.3/dist/hls.light.min.js; style-src 'self'; img-src 'self' data: https://static-cdn.jtvnw.net https://vod-secure.twitch.tv https://vod-metro.twitch.tv https://vod-pop-secure.twitch.tv; connect-src 'self'; media-src 'self'; base-uri 'none'; frame-ancestors 'none'"

// SecureHeaders wraps both local and authenticated remote HTTP entry points.
func SecureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}
