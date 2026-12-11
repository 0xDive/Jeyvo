package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/privatefile"
)

// There are two intentionally independent web listeners:
//   - local: 127.0.0.1:8765; original local-only handler, no password
//   - remote: 127.0.0.1:8766 behind a proxy, OR the Tailscale IP:8766
//
// The remote listener always authenticates. A proxy can never disguise a
// remote user as a local user by rewriting Host or X-Forwarded-For.
const defaultRemotePort = 8766

var tailscaleIPv4Network = netip.MustParsePrefix("100.64.0.0/10")
var remoteDNSName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$`)

type remoteWebRuntime struct {
	Mode    string `json:"active_mode"`
	Address string `json:"listen_address,omitempty"`
	Error   string `json:"error,omitempty"`
	Origin  string `json:"-"`
	Port    int    `json:"-"`
	IP      string `json:"-"`
}

type remoteWebPolicy struct {
	mode   string
	origin string
	port   int
	ip     string
}

func remoteMode(s Settings) string {
	if s.RemoteAccessMode == "" {
		return "local"
	}
	return s.RemoteAccessMode
}

func remotePort(s Settings) int {
	if s.RemoteAccessPort == 0 {
		return defaultRemotePort
	}
	return s.RemoteAccessPort
}

func validateRemoteSettings(s Settings) error {
	switch remoteMode(s) {
	case "local", "proxy", "tailscale":
	default:
		return errors.New("неизвестный режим веб-доступа")
	}
	port := remotePort(s)
	if port < 1024 || port > 65535 {
		return errors.New("порт удалённого доступа должен быть от 1024 до 65535")
	}
	if strings.TrimSpace(s.RemoteAccessOrigin) != s.RemoteAccessOrigin || len(s.RemoteAccessOrigin) > 256 {
		return errors.New("неверный HTTPS-адрес туннеля")
	}
	if s.RemoteAccessOrigin != "" {
		u, err := url.Parse(s.RemoteAccessOrigin)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" ||
			!remoteDNSName.MatchString(strings.ToLower(u.Hostname())) ||
			strings.HasPrefix(u.Hostname(), ".") || strings.Contains(u.Hostname(), "..") ||
			u.Hostname() == "localhost" || net.ParseIP(u.Hostname()) != nil {
			return errors.New("для туннеля укажите HTTPS-домен без пути, например https://sw.example.com")
		}
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			if err != nil || port < 1 || port > 65535 {
				return errors.New("неверный порт HTTPS-домена")
			}
		}
	}
	if remoteMode(s) == "proxy" && s.RemoteAccessOrigin == "" {
		return errors.New("укажите публичный HTTPS-адрес Cloudflare Tunnel или Tailscale Serve")
	}
	if s.RemoteTailscaleIP != "" {
		addr, err := netip.ParseAddr(s.RemoteTailscaleIP)
		if err != nil || !tailscaleIPv4Network.Contains(addr) {
			return errors.New("Tailscale IP должен принадлежать диапазону 100.64.0.0/10")
		}
	}
	return nil
}

func (s *Store) hasRemoteAccessKey() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.remoteKeySet
}

func (s *Store) verifyRemoteAccessKey(key string) bool {
	if len(key) != 43 { // 32 cryptographically random bytes in base64url
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.remoteKeySet {
		return false
	}
	h := sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(h[:], s.remoteKeyHash[:]) == 1
}

func (s *Store) rotateRemoteAccessKey() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(random)
	hash := sha256.Sum256([]byte(key))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := privatefile.Write(s.remoteKeyFile, hash[:]); err != nil {
		return "", err
	}
	s.remoteKeyHash = hash
	s.remoteKeySet = true
	// This is the only time the raw key is returned; it is not logged or
	// written into state.json, browser storage, diagnostics or backups.
	return key, nil
}

func (s *Store) revokeRemoteAccessKey() error {
	// Disable admission first, including for a remote listener that has not
	// yet been restarted, before invalidating the persisted key.
	if err := s.change(func(d *DiskState) error {
		d.Settings.RemoteAccessMode = "local"
		return nil
	}); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.remoteKeyFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.remoteKeyHash = [32]byte{}
	s.remoteKeySet = false
	return nil
}

func (s *Store) remoteAccessStatus() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	settings := s.data.Settings
	rt := s.accessRuntime
	if rt.Mode == "" {
		rt.Mode = "local"
	}
	restart := remoteMode(settings) != rt.Mode
	if rt.Mode != "local" {
		restart = restart || remotePort(settings) != rt.Port || settings.RemoteAccessOrigin != rt.Origin || settings.RemoteTailscaleIP != rt.IP
	}
	return map[string]any{
		"active_mode":      rt.Mode,
		"listen_address":   rt.Address,
		"error":            rt.Error,
		"restart_required": restart,
		"key_set":          s.remoteKeySet,
	}
}

func (s *Store) setRemoteRuntime(rt remoteWebRuntime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessRuntime = rt
}

func (s *Store) remoteSettings() PublicSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := publicSettings(s.data.Settings)
	p.RemoteAccessKeySet = s.remoteKeySet
	return p
}

func findTailscaleIP() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, nic := range interfaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		// Do not accidentally select an unrelated carrier-grade NAT interface.
		if !strings.Contains(strings.ToLower(nic.Name), "tailscale") {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err == nil && tailscaleIPv4Network.Contains(prefix.Addr()) {
				return prefix.Addr().String(), nil
			}
		}
	}
	return "", errors.New("Tailscale IPv4 не найден; запустите Tailscale или укажите его IP вручную")
}

func configuredRemoteWebPolicy(s Settings, localPort int) (remoteWebPolicy, string, error) {
	if err := validateRemoteSettings(s); err != nil {
		return remoteWebPolicy{}, "", err
	}
	mode := remoteMode(s)
	if mode == "local" {
		return remoteWebPolicy{}, "", nil
	}
	port := remotePort(s)
	if port == localPort {
		return remoteWebPolicy{}, "", errors.New("порты локальной и удалённой панелей должны различаться")
	}
	p := remoteWebPolicy{mode: mode, port: port, origin: s.RemoteAccessOrigin, ip: s.RemoteTailscaleIP}
	if mode == "proxy" {
		return p, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), nil
	}
	if p.ip == "" {
		ip, err := findTailscaleIP()
		if err != nil {
			return remoteWebPolicy{}, "", err
		}
		p.ip = ip
	}
	return p, net.JoinHostPort(p.ip, strconv.Itoa(port)), nil
}

func (p remoteWebPolicy) allows(store *Store, r *http.Request) bool {
	store.mu.RLock()
	s := store.data.Settings
	store.mu.RUnlock()
	// Configuration changes invalidate the *old* endpoint immediately. To
	// enable a new endpoint/rebind, an explicit restart is necessary.
	if remoteMode(s) != p.mode || remotePort(s) != p.port || s.RemoteAccessOrigin != p.origin ||
		(s.RemoteTailscaleIP != "" && s.RemoteTailscaleIP != p.ip) {
		return false
	}
	peerHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	peer, err := netip.ParseAddr(peerHost)
	if err != nil {
		return false
	}
	var allowedOrigin string
	switch p.mode {
	case "proxy":
		if !peer.IsLoopback() {
			return false
		}
		parsed, err := url.Parse(p.origin)
		if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
			return false
		}
		allowedOrigin = strings.TrimSuffix(p.origin, "/")
	case "tailscale":
		if !tailscaleIPv4Network.Contains(peer) || r.Host != net.JoinHostPort(p.ip, strconv.Itoa(p.port)) {
			return false
		}
		allowedOrigin = "http://" + r.Host
	default:
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, allowedOrigin) {
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	return true
}

func remoteAccessChallenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Jeyvo Remote", charset="UTF-8"`)
	httpapi.WriteError(w, http.StatusUnauthorized, "Для удалённого доступа нужен логин jeyvo и отдельный ключ")
}

func (p remoteWebPolicy) authorize(w http.ResponseWriter, r *http.Request, store *Store) bool {
	now := time.Now().UTC()
	if !p.allows(store, r) {
		store.accessAudit.record(p.mode, r.RemoteAddr, "blocked_policy", now)
		httpapi.WriteError(w, http.StatusForbidden, "Удалённый доступ запрещён или адрес не совпадает с настройкой")
		return false
	}
	username, key, ok := r.BasicAuth()
	if !ok || username != "jeyvo" || !store.verifyRemoteAccessKey(key) {
		limited := store.accessAudit.badCredential(r.RemoteAddr, now)
		if limited {
			store.accessAudit.record(p.mode, r.RemoteAddr, "rate_limited", now)
			w.Header().Set("Retry-After", "60")
			httpapi.WriteError(w, http.StatusTooManyRequests, "Слишком много неверных попыток. Повторите через минуту")
		} else {
			store.accessAudit.record(p.mode, r.RemoteAddr, "invalid_key", now)
			remoteAccessChallenge(w)
		}
		return false
	}
	store.accessAudit.clearFailure(r.RemoteAddr)
	store.accessAudit.record(p.mode, r.RemoteAddr, "allowed", now)
	return true
}
