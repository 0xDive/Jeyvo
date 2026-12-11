package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
)

// Client-Integrity is an *unofficial* Twitch playback API mechanism.  Its
// value is produced by Twitch's own script inside a local Chromium browser,
// not synthesized by Jeyvo. Do not expose it in JSON API, log files,
// Telegram messages, URLs or JavaScript sent to Jeyvo's web interface.
// DeviceID and token are one pair, and the pair is bound to a Twitch session.
// Twitch may change this private contract at any time.
type twitchIntegrityCredential struct {
	Token       string    `json:"token"`
	DeviceID    string    `json:"device_id"`
	ExpiresAt   time.Time `json:"expires_at"`
	SessionHash string    `json:"session_hash"`
}

type TwitchIntegrityStatus struct {
	State     string    `json:"state"` // missing, ready, refreshing, expired, error
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Error     string    `json:"error,omitempty"`
}

var errIntegrityCached = errors.New("Client-Integrity already cached")

var twitchChannelSlugRE = regexp.MustCompile(`^[a-zA-Z0-9_]{2,25}$`)
var twitchDeviceIDRE = regexp.MustCompile(`^[a-zA-Z0-9]{32}$`)

// These are functions rather than a network-bound dependency so CI logic can
// be checked without opening the actual Twitch website in tests.
var acquireIntegrityInBrowser = acquireClientIntegrityInBrowser

func twitchSessionFingerprint(token string) string {
	if token == "" {
		return "anonymous"
	}
	hash := sha256.Sum256([]byte("jeyvo/twitch-integrity/v1/" + token))
	return hex.EncodeToString(hash[:])
}

func (c twitchIntegrityCredential) valid(sessionToken string) bool {
	return validIntegrityText(c.Token) && twitchDeviceIDRE.MatchString(c.DeviceID) && c.SessionHash == twitchSessionFingerprint(sessionToken) && time.Until(c.ExpiresAt) > time.Minute
}

func validIntegrityText(s string) bool {
	if len(s) < 16 || len(s) > 8192 {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 127 {
			return false
		}
	}
	return true
}

func (a *TwitchAuth) loadIntegrity() error {
	a.integrityFile = filepath.Join(filepath.Dir(a.file), "twitch_integrity.json")
	data, err := privatefile.Read(a.integrityFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(a.integrityFile, 0600); err != nil {
			return err
		}
	}
	var cache twitchIntegrityCredential
	if json.Unmarshal(data, &cache) != nil || !cache.valid(a.creds.Token) {
		// A previous token is not carried across logins or reused when expired.
		_ = os.Remove(a.integrityFile)
		return nil
	}
	a.integrity = cache
	return nil
}

func (a *TwitchAuth) integrityStatusLocked() TwitchIntegrityStatus {
	if a.integrityBusy {
		return TwitchIntegrityStatus{State: "refreshing"}
	}
	if a.integrity.valid(a.creds.Token) {
		return TwitchIntegrityStatus{State: "ready", ExpiresAt: a.integrity.ExpiresAt}
	}
	if a.integrityError != "" {
		return TwitchIntegrityStatus{State: "error", Error: a.integrityError}
	}
	if a.integrity.Token != "" {
		return TwitchIntegrityStatus{State: "expired"}
	}
	return TwitchIntegrityStatus{State: "missing"}
}

func (a *TwitchAuth) integrityHeaders() (map[string]string, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.integrity.valid(a.creds.Token) {
		return nil, false
	}
	return map[string]string{"Client-Integrity": a.integrity.Token, "Device-Id": a.integrity.DeviceID}, true
}

func (a *TwitchAuth) clearIntegrityLocked() {
	a.integrity = twitchIntegrityCredential{}
	a.integrityError = ""
	a.integrityRetryAfter = time.Time{}
	_ = os.Remove(a.integrityFile)
}

// refreshIntegrity obtains the token in a short-lived isolated Chromium
// browser. force=true is only used by an explicit user action from localhost;
// automatic retries back off to avoid opening browsers on every HLS poll.
func (a *TwitchAuth) reserveIntegrity(channel string, force bool) error {
	if !twitchChannelSlugRE.MatchString(channel) {
		return errors.New("неверный канал Twitch")
	}
	a.mu.Lock()
	if a.integrityBusy {
		a.mu.Unlock()
		return errors.New("Client-Integrity уже обновляется")
	}
	if !force && a.integrity.valid(a.creds.Token) {
		a.mu.Unlock()
		return errIntegrityCached
	}
	if !force && time.Now().Before(a.integrityRetryAfter) {
		a.mu.Unlock()
		return errors.New("повторная проверка Client-Integrity отложена")
	}
	a.integrityBusy = true
	a.integrityError = ""
	a.mu.Unlock()
	return nil
}

func (a *TwitchAuth) refreshIntegrity(ctx context.Context, channel string, force bool) error {
	if err := a.reserveIntegrity(channel, force); err != nil {
		if errors.Is(err, errIntegrityCached) {
			return nil
		}
		return err
	}
	return a.refreshIntegrityReserved(ctx, channel)
}

func (a *TwitchAuth) refreshIntegrityReserved(ctx context.Context, channel string) error {
	a.mu.RLock()
	sessionToken := a.creds.Token
	sessionHash := twitchSessionFingerprint(sessionToken)
	root := filepath.Dir(a.file)
	a.mu.RUnlock()

	localCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	c, err := acquireIntegrityInBrowser(localCtx, root, channel, sessionToken)
	if err == nil {
		if !validIntegrityText(c.Token) || !twitchDeviceIDRE.MatchString(c.DeviceID) || time.Until(c.ExpiresAt) <= time.Minute {
			err = errors.New("Twitch вернул некорректный или истёкший Client-Integrity")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.integrityBusy = false
	// Login or logout may have happened while Chrome was running.
	if twitchSessionFingerprint(a.creds.Token) != sessionHash {
		return errors.New("аккаунт Twitch изменился во время обновления")
	}
	if err != nil {
		// Never report raw browser errors / HTTP response bodies to the UI.
		a.integrityError = "Не удалось получить Client-Integrity. Проверьте Chromium и подключение к Twitch."
		a.integrityRetryAfter = time.Now().Add(15 * time.Minute)
		return fmt.Errorf("Client-Integrity: %w", errors.New(a.integrityError))
	}
	c.SessionHash = sessionHash
	if err = writeTwitchIntegrity(a.integrityFile, c); err != nil {
		a.integrityError = "Не удалось сохранить Client-Integrity"
		a.integrityRetryAfter = time.Now().Add(5 * time.Minute)
		return errors.New(a.integrityError)
	}
	a.integrity = c
	a.integrityError = ""
	a.integrityRetryAfter = time.Time{}
	return nil
}

func writeTwitchIntegrity(path string, c twitchIntegrityCredential) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return privatefile.Write(path, raw)
}

// Kick off a refresh without tying Chrome's lifetime to the browser HTTP
// request (the browser UI polls /api/state to show the result).
func (a *TwitchAuth) startIntegrityRefresh(ctx context.Context, channel string) error {
	if err := a.reserveIntegrity(channel, true); err != nil {
		return err
	}
	go func() { _ = a.refreshIntegrityReserved(ctx, channel) }()
	return nil
}

func normalizeIntegrityChannel(s string) string {
	s = strings.TrimSpace(s)
	if !twitchChannelSlugRE.MatchString(s) {
		return "twitch"
	}
	return strings.ToLower(s)
}

// A rejected cached token must not be sent with future playback requests.
// Keep the refresh cooldown to prevent repeatedly launching Chromium.
func (a *TwitchAuth) invalidateIntegrity() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.integrity = twitchIntegrityCredential{}
	_ = os.Remove(a.integrityFile)
}
