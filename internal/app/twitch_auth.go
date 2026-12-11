package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
)

// Twitch playback relies on Twitch's unofficial GraphQL API. Official OAuth
// access tokens issued to third-party applications cannot be substituted for
// Twitch's first-party web session. Never ask for Twitch passwords.
var twitchValidateEndpoint = "https://id.twitch.tv/oauth2/validate"

// Only an explicit 401 from the token validation endpoint proves that a saved
// session was revoked. A transient or unexpected HTTP 200 response must not
// silently erase a valid credential.
var errTwitchTokenRevoked = errors.New("Twitch отклонил токен или сессия истекла")

var twitchSessionTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_]{20,256}$`)

type twitchCredential struct {
	Token     string    `json:"token"`
	Login     string    `json:"login"`
	UserID    string    `json:"user_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type TwitchSessionStatus struct {
	Integrity     TwitchIntegrityStatus `json:"integrity"`
	Connected     bool                  `json:"connected"`
	Login         string                `json:"login,omitempty"`
	ExpiresAt     time.Time             `json:"expires_at,omitempty"`
	ExpiryUnknown bool                  `json:"expiry_unknown,omitempty"`
	Playback      string                `json:"playback"` // unknown, accepted, fallback, anonymous
	Warning       string                `json:"warning,omitempty"`
	Browser       string                `json:"browser"` // idle, waiting, connected, error
	LoginBrowser  string                `json:"login_browser,omitempty"`
	Error         string                `json:"error,omitempty"`
}

type TwitchAuth struct {
	mu     sync.RWMutex
	file   string
	client *http.Client
	creds  twitchCredential

	playback     string
	warning      string
	browser      string
	browserError string
	loginBrowser string
	cancel       context.CancelFunc
	loginID      uint64
	pairCode     string
	pairUntil    time.Time

	integrityFile       string
	integrity           twitchIntegrityCredential
	integrityBusy       bool
	integrityError      string
	integrityRetryAfter time.Time
}

func newTwitchAuth(dataDir string, client *http.Client) (*TwitchAuth, error) {
	a := &TwitchAuth{file: filepath.Join(dataDir, "twitch_session.json"), client: client, playback: "anonymous", browser: "idle"}
	data, err := privatefile.Read(a.file)
	if errors.Is(err, os.ErrNotExist) {
		if e := a.loadIntegrity(); e != nil {
			return nil, e
		}
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &a.creds); err != nil {
		return nil, fmt.Errorf("повреждены настройки сессии Twitch: %w", err)
	}
	if !twitchSessionTokenPattern.MatchString(a.creds.Token) {
		a.creds = twitchCredential{}
	}
	if a.creds.Token != "" {
		a.playback = "unknown"
	}
	// privatefile.Read transparently migrates legacy plaintext sessions to
	// DPAPI on Windows. No repeated file writes on subsequent launches.
	// Restrict old file permissions, even when migrated from an older release.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(a.file, 0600); err != nil {
			return nil, err
		}
	}
	if err := a.loadIntegrity(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *TwitchAuth) Status() TwitchSessionStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	st := TwitchSessionStatus{Connected: a.creds.Token != "", Playback: a.playback, Integrity: a.integrityStatusLocked(),
		Browser: a.browser, Error: a.browserError, LoginBrowser: a.loginBrowser, Warning: a.warning}
	if st.Connected {
		st.Login = a.creds.Login
		st.ExpiresAt = a.creds.ExpiresAt
		st.ExpiryUnknown = a.creds.ExpiresAt.IsZero()
		// expires_in is advisory. Only Twitch's 401 can prove revocation;
		// a stored timestamp in the past must not label a live session invalid.
	}
	return st
}

func (a *TwitchAuth) token() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	// Do not suppress a browser auth-token based on an estimated expiry.
	// Twitch may still accept it, and a real 401 is handled by the
	// authenticated request / periodic validation.
	return a.creds.Token
}

func (a *TwitchAuth) validate(ctx context.Context, token string) (twitchCredential, error) {
	var empty twitchCredential
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "OAuth "))
	if !twitchSessionTokenPattern.MatchString(token) {
		return empty, errors.New("неверный формат токена Twitch")
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", twitchValidateEndpoint, nil)
	if err != nil {
		return empty, err
	}
	req.Header.Set("Authorization", "OAuth "+token)
	response, err := a.client.Do(req)
	if err != nil {
		return empty, errors.New("не удалось проверить сессию Twitch; проверьте соединение")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return empty, errTwitchTokenRevoked
	}
	if response.StatusCode != 200 {
		return empty, fmt.Errorf("проверка Twitch: HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return empty, err
	}
	var v struct {
		ClientID  string `json:"client_id"`
		Login     string `json:"login"`
		UserID    string `json:"user_id"`
		ExpiresIn *int   `json:"expires_in"`
	}
	// Never include the response body or the secret token in an error: Twitch
	// responses can vary, and this error is shown in the browser UI.
	if err := json.Unmarshal(raw, &v); err != nil {
		return empty, errors.New("Twitch вернул некорректный ответ при проверке сессии (ожидался JSON)")
	}
	if v.ClientID == "" {
		return empty, errors.New("Twitch не вернул client_id при проверке сессии")
	}
	// Only web-session OAuth tokens are suitable for private playback GQL.
	// Official third-party application tokens are not accepted there.
	if v.ClientID != twitchClientID {
		return empty, errors.New("нужен auth-token браузерной сессии twitch.tv, а не токен стороннего OAuth-приложения")
	}
	if v.Login == "" || v.UserID == "" {
		return empty, errors.New("Twitch не вернул данные пользователя (login/user_id); проверьте вход на twitch.tv")
	}
	if v.ExpiresIn == nil {
		return empty, errors.New("Twitch не вернул срок действия сессии (expires_in)")
	}
	if *v.ExpiresIn < 0 {
		return empty, errors.New("Twitch вернул некорректный срок действия сессии (expires_in < 0)")
	}
	// HTTP 200 with a matching first-party Client ID and an account is a
	// successful validation even if Twitch reports expires_in=0.  Zero
	// cannot be used to calculate an expiration timestamp.  Leave it
	// unknown and let Twitch's 401 responses determine invalidation.
	var expiresAt time.Time
	if *v.ExpiresIn > 0 {
		expiresAt = time.Now().Add(time.Duration(*v.ExpiresIn) * time.Second)
	}
	return twitchCredential{Token: token, Login: v.Login, UserID: v.UserID,
		ExpiresAt: expiresAt}, nil
}

func (a *TwitchAuth) Import(ctx context.Context, token string) (TwitchSessionStatus, error) {
	return a.importToken(ctx, token, 0)
}

func (a *TwitchAuth) importToken(ctx context.Context, token string, loginID uint64) (TwitchSessionStatus, error) {
	cred, err := a.validate(ctx, token)
	if err != nil {
		return a.Status(), err
	}
	if err := ctx.Err(); err != nil {
		return a.Status(), err
	}
	a.mu.Lock()
	if loginID != 0 && (loginID != a.loginID || a.browser != "waiting") {
		a.mu.Unlock()
		return a.Status(), errors.New("окно входа уже закрыто")
	}
	if err := writeTwitchCredential(a.file, cred); err != nil {
		a.mu.Unlock()
		return TwitchSessionStatus{}, fmt.Errorf("не удалось сохранить сессию: %w", err)
	}
	a.clearIntegrityLocked()
	a.creds = cred
	a.playback, a.warning, a.browser, a.browserError = "unknown", "", "connected", ""
	// Manual import invalidates an in-flight browser login, so a delayed
	// cookie from the old window can't overwrite the account.
	cancel := a.cancel
	a.cancel = nil
	a.loginID++
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return TwitchSessionStatus{Connected: true, Login: cred.Login, ExpiresAt: cred.ExpiresAt, ExpiryUnknown: cred.ExpiresAt.IsZero(), Playback: "unknown", Browser: "connected", Integrity: TwitchIntegrityStatus{State: "missing"}}, nil
}

func writeTwitchCredential(path string, c twitchCredential) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return privatefile.Write(path, raw)
}

// Twitch's token validation contract requires checking sessions at startup
// and hourly thereafter. Authentication failures are not recording failures.
func (a *TwitchAuth) RunValidator(ctx context.Context) {
	a.ValidateCurrent(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.ValidateCurrent(ctx)
		}
	}
}

func (a *TwitchAuth) ValidateCurrent(ctx context.Context) {
	a.mu.RLock()
	old := a.creds
	a.mu.RUnlock()
	if old.Token == "" {
		return
	}
	current, err := a.validate(ctx, old.Token)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.creds.Token != old.Token {
		return
	} // switched account while checking
	if err != nil {
		// Twitch explicitly revoked or expired the token: stop using it.
		// Network failures are temporary and must not destroy the session.
		if errors.Is(err, errTwitchTokenRevoked) {
			_ = os.Remove(a.file)
			a.creds = twitchCredential{}
			a.clearIntegrityLocked()
			a.playback = "anonymous"
			a.warning = "Сессия Twitch завершилась. Подключите аккаунт заново."
		} else {
			a.warning = "Сессию Twitch временно не удалось перепроверить: " + err.Error()
		}
		return
	}
	if err := writeTwitchCredential(a.file, current); err != nil {
		a.warning = "Сессия проверена, но не удалось сохранить обновлённый срок действия."
		return
	}
	a.creds = current
	if a.playback != "fallback" {
		a.warning = ""
	}
}

func (a *TwitchAuth) Disconnect() error {
	a.CancelLogin()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.Remove(a.file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.creds = twitchCredential{}
	a.clearIntegrityLocked()
	a.playback, a.warning, a.browser, a.browserError = "anonymous", "", "idle", ""
	return nil
}

func (a *TwitchAuth) setPlayback(ok bool, detail string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.creds.Token == "" {
		return
	}
	if ok {
		a.playback, a.warning = "accepted", ""
	} else {
		a.playback, a.warning = "fallback", detail
	}
}

func (a *TwitchAuth) CancelLogin() {
	a.mu.Lock()
	cancel := a.cancel
	a.cancel = nil
	a.loginID++
	if a.browser == "waiting" {
		a.browser = "idle"
	}
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func tokenFromWebCookie(raw string) string {
	// In public HTTP responses never serialize this value. The secret stays
	// inside a TwitchAuth instance and the 0600 credential file only.
	if twitchSessionTokenPattern.MatchString(raw) {
		return raw
	}
	return ""
}

func secureRandom(n int) string {
	const hex = "0123456789abcdef"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	out := make([]byte, len(buf)*2)
	for i, v := range buf {
		out[i*2] = hex[v>>4]
		out[i*2+1] = hex[v&15]
	}
	return string(out)
}

// NewPairingCode creates an unpredictable one-use code. It is only returned
// to the local dashboard after a deliberate click, never through /api/state.
func (a *TwitchAuth) NewPairingCode() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	code := hex.EncodeToString(buf)
	a.mu.Lock()
	a.pairCode = code
	a.pairUntil = time.Now().Add(5 * time.Minute)
	a.mu.Unlock()
	return code, nil
}
func (a *TwitchAuth) ConsumePairingCode(code string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pairCode) != 64 || time.Now().After(a.pairUntil) || len(code) != len(a.pairCode) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(a.pairCode), []byte(code)) != 1 {
		return false
	}
	a.pairCode = ""
	a.pairUntil = time.Time{}
	return true
}
