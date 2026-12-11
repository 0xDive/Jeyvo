package app

import (
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Remote access uses HTTP Basic (not server-side login sessions). This bounded,
// in-memory audit deliberately never stores URLs, Authorization headers, keys,
// cookies, user agents or any media paths. It resets on server restart.
type remoteAccessActivity struct {
	mu           sync.Mutex
	accepted     uint64
	rejected     uint64
	throttled    uint64
	lastAccepted time.Time
	events       []remoteAccessEvent
	failures     map[string]remoteFailureWindow
}
type remoteFailureWindow struct {
	start time.Time
	count int
}
type remoteAccessEvent struct {
	At        time.Time `json:"at"`
	Result    string    `json:"result"`
	Transport string    `json:"transport"`
	Peer      string    `json:"peer"`
}
type remoteAccessSummary struct {
	Accepted     uint64              `json:"accepted"`
	Rejected     uint64              `json:"rejected"`
	Throttled    uint64              `json:"throttled"`
	LastAccepted *time.Time          `json:"last_accepted,omitempty"`
	Events       []remoteAccessEvent `json:"events"`
	Note         string              `json:"note"`
}

func safeRemotePeer(remoteAddr, mode string) string {
	if mode == "proxy" {
		return "Туннель (пользовательский IP неизвестен)"
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return "Неизвестный адрес"
	}
	parsed, err := netip.ParseAddr(host)
	if err != nil || !parsed.IsValid() {
		return "Неизвестный адрес"
	}
	// No untrusted proxy-forwarded headers (X-Forwarded-For etc.).
	return parsed.String()
}

func (a *remoteAccessActivity) record(mode, remoteAddr, result string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch result {
	case "allowed":
		a.accepted++
		a.lastAccepted = now
	case "rate_limited":
		a.throttled++
	default:
		a.rejected++
	}
	a.events = append(a.events, remoteAccessEvent{At: now.UTC(), Result: result, Transport: mode, Peer: safeRemotePeer(remoteAddr, mode)})
	if len(a.events) > 40 {
		a.events = append([]remoteAccessEvent(nil), a.events[len(a.events)-40:]...)
	}
}

// Wrong credentials alone are limited; a correct key is ALWAYS accepted even
// after another user has sent wrong guesses through the same reverse proxy.
// A 256-bit key already resists guessing; this is an additional resource guard.
func (a *remoteAccessActivity) badCredential(remoteAddr string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failures == nil {
		a.failures = make(map[string]remoteFailureWindow)
	}
	// Bound memory when clients cycle their address or present malformed traffic.
	if len(a.failures) > 256 {
		for addr, f := range a.failures {
			if now.Sub(f.start) > 2*time.Minute {
				delete(a.failures, addr)
			}
		}
		if len(a.failures) > 256 {
			a.failures = make(map[string]remoteFailureWindow)
		}
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = "invalid"
	}
	host = strings.TrimSpace(host)
	f := a.failures[host]
	if now.Sub(f.start) >= time.Minute || f.start.IsZero() {
		f = remoteFailureWindow{start: now}
	}
	f.count++
	a.failures[host] = f
	return f.count > 12
}
func (a *remoteAccessActivity) clearFailure(remoteAddr string) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return
	}
	a.mu.Lock()
	delete(a.failures, host)
	a.mu.Unlock()
}
func (a *remoteAccessActivity) summary() remoteAccessSummary {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := remoteAccessSummary{Accepted: a.accepted, Rejected: a.rejected, Throttled: a.throttled, Events: make([]remoteAccessEvent, 0, len(a.events)), Note: "Временная статистика с момента запуска. HTTP Basic не создаёт серверных сессий; для немедленного отзыва всех входов замените ключ."}
	if !a.lastAccepted.IsZero() {
		t := a.lastAccepted
		out.LastAccepted = &t
	}
	for i := len(a.events) - 1; i >= 0; i-- {
		out.Events = append(out.Events, a.events[i])
	}
	return out
}
