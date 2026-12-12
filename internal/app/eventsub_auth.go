package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
)

var eventSubDeviceURL = "https://id.twitch.tv/oauth2/device"
var eventSubTokenURL = "https://id.twitch.tv/oauth2/token"
var eventSubHelixURL = "https://api.twitch.tv/helix"
var eventSubValidateURL = "https://id.twitch.tv/oauth2/validate"

type eventSubToken struct {
	ReauthorizationRequired bool      `json:"reauthorization_required,omitempty"`
	ClientID                string    `json:"client_id"`
	Access                  string    `json:"access_token"`
	Refresh                 string    `json:"refresh_token"`
	User                    string    `json:"user,omitempty"`
	ExpiresAt               time.Time `json:"expires_at,omitempty"`
}

// Twitch can permanently revoke a refresh token; repeating that same request
// cannot restore access and must not flood the journal.
var errEventSubReauthorizationRequired = errors.New("Twitch отклонил refresh token; требуется повторная авторизация EventSub в настройках")

type EventSubStatus struct {
	Connected        bool      `json:"connected"`
	User             string    `json:"user,omitempty"`
	UserCode         string    `json:"user_code,omitempty"`
	VerificationURI  string    `json:"verification_uri,omitempty"`
	Pending          bool      `json:"pending"`
	Active           bool      `json:"active"`
	Subscribed       int       `json:"subscribed"`
	Error            string    `json:"error,omitempty"`
	ClientID         string    `json:"client_id,omitempty"`
	RetryAt          time.Time `json:"retry_at,omitempty"`
	LastValidated    time.Time `json:"last_validated,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
	LastTokenRefresh time.Time `json:"last_token_refresh,omitempty"`
	AuthState        string    `json:"auth_state,omitempty"`
	// ConnectionState describes the actual websocket/subscriptions, not OAuth alone.
	ConnectionState string    `json:"connection_state"`
	Expected        int       `json:"expected_subscriptions"`
	LastConnected   time.Time `json:"last_connected,omitempty"`
	LastHeartbeat   time.Time `json:"last_heartbeat,omitempty"`
	LastEvent       time.Time `json:"last_event,omitempty"`
	WaitingChannels bool      `json:"waiting_channels,omitempty"`
}

type eventSubService struct {
	mu            sync.RWMutex
	dataDir       string
	file          string
	client        *http.Client
	creds         eventSubToken
	status        EventSubStatus
	cancel        context.CancelFunc
	liveCancel    context.CancelFunc
	channelIDs    map[string]string // Twitch broadcaster_user_id -> Jeyvo channel ID
	deviceAttempt uint64            // invalidates old browser/device approvals after reconnect or logout
	refreshMu     sync.Mutex        // public-client refresh tokens are single-use
	validateMu    sync.Mutex        // one validator per session; no redundant requests
}

var twitchClientIDPattern = regexp.MustCompile(`^[a-zA-Z0-9]{10,64}$`)

func newEventSubService(dataDir string, client *http.Client) (*eventSubService, error) {
	es := &eventSubService{dataDir: dataDir, file: filepath.Join(dataDir, "eventsub.secret"), client: client, channelIDs: make(map[string]string)}
	b, err := privatefile.Read(es.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("секрет EventSub: %w", err)
	}
	if err == nil && len(b) > 0 {
		if json.Unmarshal(b, &es.creds) != nil {
			return nil, errors.New("не удалось прочитать сохранённую авторизацию EventSub")
		}
		es.status = EventSubStatus{Connected: es.creds.Access != "" && !es.creds.ReauthorizationRequired, User: es.creds.User, ClientID: es.creds.ClientID, AuthState: "restored", ExpiresAt: es.creds.ExpiresAt}
		if es.creds.ReauthorizationRequired {
			es.status.AuthState = "reauthorization_required"
			es.status.Error = errEventSubReauthorizationRequired.Error()
		}
	}
	return es, nil
}
func (es *eventSubService) Status() EventSubStatus {
	es.mu.RLock()
	defer es.mu.RUnlock()
	s := es.status
	// A saved/validated OAuth token is not proof of a live EventSub connection.
	switch {
	case s.Pending:
		s.ConnectionState = "authorizing"
	case s.AuthState == "reauthorization_required":
		s.ConnectionState = "reauthorization_required"
	case s.Active && s.Subscribed > 0 && s.Error != "":
		s.ConnectionState = "degraded"
	case s.Active && s.Subscribed > 0 && s.Expected > 0 && s.Subscribed < s.Expected:
		s.ConnectionState = "partial"
	case s.Active && s.Subscribed > 0:
		s.ConnectionState = "active"
	case s.WaitingChannels && s.Connected:
		s.ConnectionState = "waiting_channels"
	case s.Error != "" && s.Connected:
		s.ConnectionState = "error"
	case s.Connected:
		s.ConnectionState = "connecting"
	default:
		s.ConnectionState = "disconnected"
	}
	return s
}
func (es *eventSubService) channelIDForUser(uid string) string {
	es.mu.RLock()
	defer es.mu.RUnlock()
	return es.channelIDs[uid]
}
func (es *eventSubService) putError(err error) {
	es.mu.Lock()
	defer es.mu.Unlock()
	if err == nil {
		es.status.RetryAt = time.Time{}
		es.status.Error = ""
	} else {
		es.status.Error = shortError(err)
		es.status.Active = false
		es.status.Subscribed = 0
		es.status.WaitingChannels = false
	}
}
func (es *eventSubService) Begin(ctx context.Context, clientID string) (EventSubStatus, error) {
	if !twitchClientIDPattern.MatchString(clientID) {
		return EventSubStatus{}, errors.New("укажи Client ID своего Twitch Developer приложения")
	}
	form := url.Values{"client_id": {clientID}, "scopes": {"chat:read"}}
	req, err := http.NewRequestWithContext(ctx, "POST", eventSubDeviceURL, strings.NewReader(form.Encode()))
	if err != nil {
		return EventSubStatus{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := es.client.Do(req)
	if err != nil {
		return EventSubStatus{}, errors.New("Twitch OAuth недоступен")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return EventSubStatus{}, fmt.Errorf("Twitch не выдал код устройства (HTTP %d). Проверь Client ID и тип приложения: Public", resp.StatusCode)
	}
	var token struct {
		Code     string `json:"device_code"`
		UserCode string `json:"user_code"`
		URI      string `json:"verification_uri"`
		Expires  int    `json:"expires_in"`
		Interval int    `json:"interval"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&token); err != nil {
		return EventSubStatus{}, errors.New("Twitch вернул некорректный код устройства")
	}
	if token.Code == "" || token.UserCode == "" || !strings.HasPrefix(token.URI, "https://www.twitch.tv/activate") {
		return EventSubStatus{}, errors.New("неполные данные подтверждения Twitch")
	}
	if token.Expires < 30 || token.Expires > 3600 {
		token.Expires = 1800
	}
	if token.Interval < 1 {
		token.Interval = 5
	}
	if token.Interval > 30 {
		token.Interval = 30
	}
	es.mu.Lock()
	if es.cancel != nil {
		es.cancel()
	}
	es.deviceAttempt++
	attempt := es.deviceAttempt
	authCtx, cancel := context.WithTimeout(context.Background(), time.Duration(token.Expires)*time.Second)
	es.cancel = cancel
	es.status = EventSubStatus{Pending: true, ClientID: clientID, UserCode: token.UserCode, VerificationURI: token.URI, Connected: es.creds.Access != "" && !es.creds.ReauthorizationRequired, User: es.creds.User, LastConnected: es.status.LastConnected, LastHeartbeat: es.status.LastHeartbeat, LastEvent: es.status.LastEvent}
	snapshot := es.status
	es.mu.Unlock()
	go es.pollDevice(authCtx, attempt, clientID, token.Code, time.Duration(token.Interval)*time.Second)
	return snapshot, nil
}
func (es *eventSubService) pollDevice(ctx context.Context, attempt uint64, clientID, deviceCode string, interval time.Duration) {
	defer func() {
		es.mu.Lock()
		if es.deviceAttempt == attempt && es.status.Pending && ctx.Err() != nil {
			es.status.Pending = false
			es.status.Error = "Время подтверждения Twitch истекло"
		}
		es.mu.Unlock()
	}()
	// Twitch requires waiting at least the interval before each poll.
	for {
		if !sleepContext(ctx, interval) {
			return
		}
		form := url.Values{"client_id": {clientID}, "device_code": {deviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "scopes": {"chat:read"}}
		req, err := http.NewRequestWithContext(ctx, "POST", eventSubTokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := es.client.Do(req)
		if err != nil {
			es.putDeviceError(attempt, errors.New("ожидание Twitch прервалось"))
			return
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
		_ = resp.Body.Close()
		if err != nil {
			es.putDeviceError(attempt, errors.New("ошибка ответа OAuth"))
			return
		}
		if resp.StatusCode != 200 {
			if strings.Contains(string(b), "authorization_pending") {
				continue
			}
			if strings.Contains(string(b), "slow_down") {
				interval += 5 * time.Second
				continue
			}
			es.putDeviceError(attempt, fmt.Errorf("Twitch не подтвердил код (HTTP %d)", resp.StatusCode))
			return
		}
		var result struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Expires int    `json:"expires_in"`
		}
		if json.Unmarshal(b, &result) != nil || result.Access == "" {
			es.putDeviceError(attempt, errors.New("в ответе Twitch нет access_token"))
			return
		}
		creds := eventSubToken{ClientID: clientID, Access: result.Access, Refresh: result.Refresh}
		if result.Expires > 0 {
			creds.ExpiresAt = time.Now().Add(time.Duration(result.Expires) * time.Second).UTC()
		}
		secret, marshalErr := json.Marshal(creds)
		if marshalErr != nil {
			es.putDeviceError(attempt, errors.New("не удалось подготовить OAuth-токен"))
			return
		}
		// A previous device flow can finish *after* the user has logged out
		// or started a new login. Hold the lock across the file commit so
		// that stale approvals cannot revive a removed session.
		es.mu.Lock()
		if es.deviceAttempt != attempt || ctx.Err() != nil {
			es.mu.Unlock()
			return
		}
		if err := privatefile.Write(es.file, secret); err != nil {
			es.status.Pending = false
			es.status.Error = "не удалось сохранить авторизацию EventSub"
			es.mu.Unlock()
			return
		}
		es.creds = creds
		es.status = EventSubStatus{Connected: true, ClientID: clientID, AuthState: "connected", ExpiresAt: creds.ExpiresAt}
		es.mu.Unlock()
		// A successful device flow can replace an account while an old EventSub
		// WebSocket remains connected. That session's subscriptions belong to
		// the *previous* authorization and must not be displayed as current.
		// Cancel after releasing es.mu (reconfigure acquires its read lock).
		es.reconfigure()
		return
	}
}
func (es *eventSubService) putDeviceError(attempt uint64, err error) {
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.deviceAttempt != attempt {
		return
	}
	es.status.Pending = false
	es.status.Error = shortError(err)
}

func (es *eventSubService) Disconnect() error {
	es.mu.Lock()
	defer es.mu.Unlock()
	es.deviceAttempt++
	if es.cancel != nil {
		es.cancel()
		es.cancel = nil
	}
	if es.liveCancel != nil {
		es.liveCancel()
		es.liveCancel = nil
	}
	if err := os.Remove(es.file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	es.creds = eventSubToken{}
	es.status = EventSubStatus{}
	es.channelIDs = map[string]string{}
	return nil
}

// Rebuild subscriptions when the set of monitored Twitch channels changes.
// The normal polling workers remain active throughout the reconnect.
func (es *eventSubService) reconfigure() {
	es.mu.RLock()
	cancel := es.liveCancel
	es.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

func (es *eventSubService) credentials() eventSubToken {
	es.mu.RLock()
	defer es.mu.RUnlock()
	return es.creds
}

// markReauthorizationRequired stores a terminal OAuth state next to the saved
// credentials, so restarting Jeyvo does not retry a revoked token. We
// keep the old tokens until the user completes the new device flow: a failed
// authorization or disk error must not silently discard their account setup.
func (es *eventSubService) markReauthorizationRequired(old eventSubToken) error {
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.creds.Access != old.Access || es.creds.ClientID != old.ClientID || es.creds.Refresh != old.Refresh {
		return nil // a newer login/refresh has replaced these credentials
	}
	next := es.creds
	next.ReauthorizationRequired = true
	body, err := json.Marshal(next)
	if err != nil {
		return err
	}
	// The in-memory stop remains in effect even when persistence fails.
	es.creds = next
	es.status.Connected = false
	es.status.AuthState = "reauthorization_required"
	es.status.RetryAt = time.Time{}
	es.status.Error = errEventSubReauthorizationRequired.Error()
	es.status.Active = false
	es.status.Subscribed = 0
	es.status.WaitingChannels = false
	if es.liveCancel != nil {
		es.liveCancel()
	}
	if err = privatefile.Write(es.file, body); err != nil {
		return fmt.Errorf("не удалось сохранить отказ Twitch OAuth: %w", err)
	}
	return nil
}

// A 400 is permanent only when Twitch explicitly reports an invalid refresh
// grant. Never include OAuth response bodies in diagnostics (they can contain
// sensitive details); this predicate is used only to classify a failure.
func twitchRefreshTokenRevoked(status int, body []byte) bool {
	if status == http.StatusUnauthorized {
		return true
	}
	if status != http.StatusBadRequest {
		return false
	}
	var response struct {
		Message     string `json:"message"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &response) != nil {
		return false
	}
	text := strings.ToLower(strings.TrimSpace(response.Message + " " + response.Error + " " + response.Description))
	return strings.Contains(text, "invalid refresh token") || strings.Contains(text, "invalid_grant") || strings.Contains(text, "revoked") || (strings.Contains(text, "refresh token") && strings.Contains(text, "expired"))
}

// refresh serializes refresh-token rotation across EventSub and Helix callers.
// Twitch public/device-flow refresh tokens can only be used once. A second
// worker must reuse the credentials stored by the first worker instead of
// trying the now-invalid old refresh token again.
func (es *eventSubService) refresh(ctx context.Context, old eventSubToken) error {
	es.refreshMu.Lock()
	defer es.refreshMu.Unlock()
	current := es.credentials()
	if current.ReauthorizationRequired {
		return errEventSubReauthorizationRequired
	}
	if old.Access != current.Access || old.ClientID != current.ClientID {
		if current.Access != "" && current.ClientID != "" {
			return nil
		}
		return errors.New("EventSub был отключён; обновление токена отменено")
	}
	if old.Refresh == "" {
		if err := es.markReauthorizationRequired(old); err != nil {
			return fmt.Errorf("%w: %v", errEventSubReauthorizationRequired, err)
		}
		return errEventSubReauthorizationRequired
	}
	form := url.Values{"client_id": {old.ClientID}, "grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}}
	req, err := http.NewRequestWithContext(ctx, "POST", eventSubTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := es.client.Do(req)
	if err != nil {
		return fmt.Errorf("не удалось связаться с Twitch для обновления OAuth: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Twitch reports an expired/revoked public-client refresh token as
		// 400 Invalid refresh token (or 401). Other 400 responses, e.g.
		// temporary validation/configuration errors, must not permanently
		// disable a usable account without evidence of token revocation.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if twitchRefreshTokenRevoked(resp.StatusCode, body) {
			if err := es.markReauthorizationRequired(old); err != nil {
				return fmt.Errorf("%w: %v", errEventSubReauthorizationRequired, err)
			}
			return errEventSubReauthorizationRequired
		}
		return fmt.Errorf("обновление EventSub OAuth: HTTP %d (повторим позже)", resp.StatusCode)
	}
	var result struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result); err != nil {
		return err
	}
	if result.Access == "" || result.Refresh == "" {
		return errors.New("Twitch не прислал новую пару токенов")
	}
	next := eventSubToken{ClientID: old.ClientID, Access: result.Access, Refresh: result.Refresh, User: old.User}
	if result.Expires > 0 {
		next.ExpiresAt = time.Now().Add(time.Duration(result.Expires) * time.Second).UTC()
	}
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	es.mu.Lock()
	if es.creds.Access != old.Access || es.creds.ClientID != old.ClientID {
		es.mu.Unlock()
		return nil // logout / reconnect while HTTP was in flight
	}
	if err := privatefile.Write(es.file, b); err != nil {
		es.mu.Unlock()
		return fmt.Errorf("не удалось надёжно сохранить обновлённый OAuth-токен: %w", err)
	}
	es.creds = next
	es.status.Connected = true
	es.status.RetryAt = time.Time{}
	es.status.Error = ""
	es.status.AuthState = "refreshed"
	es.status.LastTokenRefresh = time.Now().UTC()
	es.status.ExpiresAt = next.ExpiresAt
	es.status.LastValidated = time.Time{}
	es.mu.Unlock()
	// A healthy EventSub websocket does not need to be disconnected on OAuth
	// rotation. Cancelling here used to cancel the *same* Helix request that
	// received 401 and prevent its retry; subscriptions then stayed dead.
	// Subsequent Helix requests use freshly stored credentials.
	return nil
}

// validateCredentials validates the restored session when Jeyvo starts
// and at most once per hour thereafter. Invalid tokens are refreshed without
// requiring the user to enter the device activation code again.
func (es *eventSubService) validateCredentials(ctx context.Context) error {
	es.validateMu.Lock()
	defer es.validateMu.Unlock()
	es.mu.RLock()
	lastValidated := es.status.LastValidated
	storedExpiry := es.creds.ExpiresAt
	es.mu.RUnlock()
	// A rejected refresh token is terminal until a new device authorization.
	// This check comes before the one-hour validation cache.
	if es.credentials().ReauthorizationRequired {
		return errEventSubReauthorizationRequired
	}
	// Periodic validation must not suppress an imminent expiry. Twitch public
	// refresh tokens rotate on every use and are persisted before reuse.
	if !lastValidated.IsZero() && time.Since(lastValidated) < time.Hour && (storedExpiry.IsZero() || time.Until(storedExpiry) > 15*time.Minute) {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		creds := es.credentials()
		if creds.Access == "" || creds.ClientID == "" {
			return errors.New("нет сохранённого EventSub OAuth")
		}
		if attempt == 0 && !creds.ExpiresAt.IsZero() && time.Until(creds.ExpiresAt) < 15*time.Minute {
			if err := es.refresh(ctx, creds); err != nil {
				return err
			}
			continue
		}
		req, err := http.NewRequestWithContext(ctx, "GET", eventSubValidateURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "OAuth "+creds.Access)
		resp, err := es.client.Do(req)
		if err != nil {
			return fmt.Errorf("Twitch OAuth validate: %w", err)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			if attempt == 0 {
				if err := es.refresh(ctx, creds); err != nil {
					return err
				}
				continue
			}
			return errors.New("Twitch не принял обновлённый EventSub OAuth; переподключи аккаунт")
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return fmt.Errorf("проверка Twitch OAuth: HTTP %d", resp.StatusCode)
		}
		var result struct {
			ClientID string `json:"client_id"`
			Login    string `json:"login"`
			Expires  int    `json:"expires_in"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result)
		_ = resp.Body.Close()
		if err != nil {
			return fmt.Errorf("Twitch OAuth validate: %w", err)
		}
		if result.ClientID == "" || result.ClientID != creds.ClientID {
			return errors.New("OAuth принадлежит другому Twitch-приложению; подключи EventSub заново")
		}
		es.mu.Lock()
		if es.creds.Access == creds.Access { // never overwrite a newer refresh or logout
			es.status.Connected = true
			es.status.LastValidated = time.Now()
			es.status.AuthState = "validated"
			es.status.RetryAt = time.Time{}
			es.status.Error = ""
			if result.Expires > 0 {
				// Persist expiration so a restart can renew an about-to-expire
				// token before the first EventSub subscription attempt.
				next := es.creds
				next.ExpiresAt = time.Now().Add(time.Duration(result.Expires) * time.Second).UTC()
				if next.ExpiresAt.After(es.creds.ExpiresAt.Add(time.Minute)) || next.ExpiresAt.Before(es.creds.ExpiresAt.Add(-time.Minute)) {
					if b, e := json.Marshal(next); e == nil {
						if e = privatefile.Write(es.file, b); e == nil {
							es.creds = next
						}
					}
				}
				es.status.ExpiresAt = es.creds.ExpiresAt
			}
			if result.Login != "" && es.creds.User != result.Login {
				next := es.creds
				next.User = result.Login
				b, marshalErr := json.Marshal(next)
				if marshalErr == nil && privatefile.Write(es.file, b) == nil {
					es.creds = next
					es.status.User = result.Login
				}
			}
		}
		es.mu.Unlock()
		return nil
	}
	return errors.New("не удалось проверить OAuth после обновления")
}
