package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/wsclient"
)

var eventSubSocketURL = "wss://eventsub.wss.twitch.tv/ws"

var errEventSubNoChannels = errors.New("нет активных Twitch-каналов")

// A partially subscribed session must be repaired: being connected to Twitch
// does not mean every selected broadcaster is receiving notifications.
var errEventSubIncomplete = errors.New("не все подписки Twitch EventSub созданы; безопасная попытка восстановления")

type eventSubFrame struct {
	Metadata struct {
		ID   string `json:"message_id"`
		Kind string `json:"message_type"`
	} `json:"metadata"`
	Payload struct {
		Session struct {
			ID                      string `json:"id"`
			ReconnectURL            string `json:"reconnect_url"`
			KeepaliveTimeoutSeconds *int   `json:"keepalive_timeout_seconds"`
		} `json:"session"`
		Subscription struct {
			Type string `json:"type"`
		} `json:"subscription"`
		Event struct {
			BroadcasterUserID string `json:"broadcaster_user_id"`
			ID                string `json:"id"`
		} `json:"event"`
	} `json:"payload"`
}

func (frame eventSubFrame) isNotification() bool {
	return frame.Metadata.Kind == "notification" || frame.Metadata.Kind == "session_notification"
}

func parseEventSubFrame(data []byte) (eventSubFrame, error) {
	var f eventSubFrame
	err := json.Unmarshal(data, &f)
	if err != nil {
		return f, err
	}
	if f.Metadata.Kind == "" {
		return f, errors.New("пустой EventSub message_type")
	}
	return f, nil
}

// helix retries exactly once with a safely rotated token after Twitch 401.
// Refreshing here (rather than at the end of a failed subscription batch)
// prevents a 401 from being concealed by "no subscriptions" after a restart.
func (es *eventSubService) helix(ctx context.Context, creds eventSubToken, method, path string, body []byte) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, eventSubHelixURL+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+creds.Access)
		req.Header.Set("Client-Id", creds.ClientID)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := es.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized || attempt == 1 {
			return resp, nil
		}
		_ = resp.Body.Close()
		if err := es.refresh(ctx, creds); err != nil {
			return nil, fmt.Errorf("Twitch OAuth: %w", err)
		}
		creds = es.credentials()
	}
	return nil, errors.New("не удалось авторизоваться в Twitch Helix")
}
func twitchLoginFromChannel(ch Channel) string {
	if platform(ch.URL) != "Twitch" {
		return ""
	}
	u, err := url.Parse(ch.URL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 0 {
		return ""
	}
	slug := strings.ToLower(parts[0])
	if len(slug) < 3 || len(slug) > 25 {
		return ""
	}
	for _, r := range slug {
		if r != '_' && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') {
			return ""
		}
	}
	return slug
}
func (es *eventSubService) twitchUserID(ctx context.Context, creds eventSubToken, slug string) (string, error) {
	resp, err := es.helix(ctx, creds, "GET", "/users?login="+url.QueryEscape(slug), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return "", errors.New("Twitch OAuth истёк (HTTP 401)")
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("Twitch Helix users HTTP %d", resp.StatusCode)
	}
	var data struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&data); err != nil {
		return "", err
	}
	if len(data.Data) == 0 || data.Data[0].ID == "" {
		return "", fmt.Errorf("Twitch не нашёл канал %s", slug)
	}
	return data.Data[0].ID, nil
}
func (es *eventSubService) subscribe(ctx context.Context, creds eventSubToken, sessionID, broadcasterID, kind string) error {
	content, _ := json.Marshal(map[string]any{"type": kind, "version": "1", "condition": map[string]string{"broadcaster_user_id": broadcasterID}, "transport": map[string]string{"method": "websocket", "session_id": sessionID}})
	resp, err := es.helix(ctx, creds, "POST", "/eventsub/subscriptions", content)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 202 && resp.StatusCode != 409 {
		return fmt.Errorf("подписка %s: HTTP %d", kind, resp.StatusCode)
	}
	return nil
}
func validEventSubReconnectURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) < 2048 && u.Scheme == "wss" && strings.EqualFold(u.Hostname(), "eventsub.wss.twitch.tv") && u.Port() == "" && u.User == nil
}

// Twitch announces the maximum permitted silence in session_welcome. 45s
// happens to work with today's default but disconnects healthy sessions if
// Twitch negotiates a longer interval. A reconnect welcome may contain null;
// retain the previous socket's negotiated timeout in that case.
func eventSubReadTimeout(announced *int, previous time.Duration) time.Duration {
	if announced == nil || *announced <= 0 {
		if previous > 0 {
			return previous
		}
		return 45 * time.Second
	}
	seconds := *announced
	if seconds < 10 {
		seconds = 10
	}
	if seconds > 600 {
		seconds = 600
	}
	// Allow for scheduling delays and a keepalive in flight. Missing a real
	// keepalive still causes a bounded reconnect without relying on chat load.
	return time.Duration(seconds)*time.Second + 12*time.Second
}

func (es *eventSubService) runSocket(ctx context.Context, m *Manager, creds eventSubToken) error {
	// Resolve user IDs before opening the WebSocket. Twitch disconnects unused
	// welcome sessions quickly; slow Helix /users requests formerly consumed
	// the entire window before the first EventSub subscription was created.
	var channels []struct{ id, slug, broadcasterID string }
	for _, ch := range m.store.read().Channels {
		if ch.Enabled {
			if slug := twitchLoginFromChannel(ch); slug != "" {
				channels = append(channels, struct{ id, slug, broadcasterID string }{id: ch.ID, slug: slug})
			}
		}
	}
	if len(channels) == 0 {
		return errEventSubNoChannels
	}
	if len(channels) > 5 {
		channels = channels[:5]
		m.logEvent("warning", "EventSub: первые 5 каналов; остальные проверяются обычным опросом (лимит стоимости подписок Twitch)")
	}
	resolved := channels[:0]
	var oauthError error
	for _, ch := range channels {
		id, err := es.twitchUserID(ctx, creds, ch.slug)
		if errors.Is(err, errEventSubReauthorizationRequired) {
			return err
		}
		if err != nil {
			if strings.Contains(err.Error(), "OAuth") {
				oauthError = err
			}
			m.logEvent("warning", "EventSub %s: %s", ch.slug, shortError(err))
			continue
		}
		ch.broadcasterID = id
		resolved = append(resolved, ch)
	}
	if len(resolved) == 0 {
		if oauthError != nil {
			return oauthError
		}
		return errors.New("не удалось разрешить Twitch ID ни одного канала")
	}
	// /users may have rotated OAuth after HTTP 401. Always use the latest
	// access token when creating subscriptions on the new socket.
	creds = es.credentials()
	socket, err := wsclient.Dial(ctx, eventSubSocketURL, nil)
	if err != nil {
		return err
	}
	// The cancellation watcher must not access the changing `socket` variable
	// while Twitch is transferring a connection on session_reconnect.
	var activeMu sync.Mutex
	active := socket
	defer func() {
		activeMu.Lock()
		_ = active.Close()
		activeMu.Unlock()
	}()
	closeWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			activeMu.Lock()
			_ = active.Close()
			activeMu.Unlock()
		case <-closeWatch:
		}
	}()
	defer close(closeWatch)
	raw, err := socket.ReadWithIdleTimeout(ctx, 15*time.Second)
	if err != nil {
		return err
	}
	hello, err := parseEventSubFrame(raw)
	if err != nil || hello.Metadata.Kind != "session_welcome" || hello.Payload.Session.ID == "" {
		return errors.New("EventSub не прислал session_welcome")
	}
	readTimeout := eventSubReadTimeout(hello.Payload.Session.KeepaliveTimeoutSeconds, 0)
	subscribed := 0
	mapping := map[string]string{}
	// Twitch will close an unused websocket when no subscription has been
	// accepted shortly after session_welcome. Bound the *first* Helix request
	// so slow HTTP cannot consume that entire window and leave a dead socket.
	firstSubscriptionDeadline := time.Now().Add(8 * time.Second)
	for _, ch := range resolved {
		subscribeCtx := ctx
		stopSubscribe := func() {}
		if subscribed == 0 {
			subscribeCtx, stopSubscribe = context.WithDeadline(ctx, firstSubscriptionDeadline)
		}
		err := es.subscribe(subscribeCtx, creds, hello.Payload.Session.ID, ch.broadcasterID, "stream.online")
		stopSubscribe()
		if err != nil {
			if errors.Is(err, errEventSubReauthorizationRequired) {
				return err
			}
			if strings.Contains(err.Error(), "OAuth") {
				oauthError = err
			}
			m.logEvent("warning", "EventSub %s: %s", ch.slug, shortError(err))
			continue
		}
		subscribed++
		mapping[ch.broadcasterID] = ch.id
		if err := es.subscribe(ctx, creds, hello.Payload.Session.ID, ch.broadcasterID, "stream.offline"); err == nil {
			subscribed++
		} else {
			if errors.Is(err, errEventSubReauthorizationRequired) {
				return err
			}
			m.logEvent("warning", "EventSub %s offline: %s", ch.slug, shortError(err))
		}
	}
	if subscribed == 0 {
		if oauthError != nil {
			return oauthError
		}
		return errors.New("ни одной подписки EventSub; проверь Client ID, лимиты и OAuth")
	}
	es.mu.Lock()
	es.channelIDs = mapping
	es.status.Active = true
	es.status.Subscribed = subscribed
	es.status.Expected = len(channels) * 2
	es.status.WaitingChannels = false
	es.status.LastConnected = time.Now()
	es.status.LastHeartbeat = es.status.LastConnected
	es.status.RetryAt = time.Time{}
	es.status.Error = ""
	es.mu.Unlock()
	defer func() { es.mu.Lock(); es.status.Active = false; es.status.Subscribed = 0; es.mu.Unlock() }()
	recent := map[string]bool{}
	// Twitch may rate-limit an individual subscription or a Helix ID lookup.
	// Retry missing subscriptions periodically, not on every keepalive. A
	// fully subscribed socket remains open until Twitch explicitly reconnects.
	var repairAfter time.Time
	if subscribed < len(channels)*2 {
		repairAfter = time.Now().Add(3 * time.Minute)
	}
	for ctx.Err() == nil {
		message, err := socket.ReadWithIdleTimeout(ctx, readTimeout)
		if err != nil {
			return err
		}
		frame, err := parseEventSubFrame(message)
		if err != nil {
			continue
		}
		// Keepalive messages prove the connection is healthy even when a
		// broadcaster has not gone live for hours. Do not confuse absence of
		// events with a dead connection in the settings screen.
		if frame.Metadata.Kind == "session_keepalive" || frame.isNotification() || frame.Metadata.Kind == "session_welcome" {
			es.mu.Lock()
			es.status.LastHeartbeat = time.Now()
			if frame.isNotification() {
				es.status.LastEvent = es.status.LastHeartbeat
			}
			es.mu.Unlock()
		}
		if !repairAfter.IsZero() && time.Now().After(repairAfter) {
			return errEventSubIncomplete
		}
		switch frame.Metadata.Kind {
		case "notification", "session_notification":
			if recent[frame.Metadata.ID] && frame.Metadata.ID != "" {
				continue
			}
			if frame.Metadata.ID != "" {
				recent[frame.Metadata.ID] = true
			}
			if len(recent) > 512 {
				recent = map[string]bool{}
			}
			if kind := frame.Payload.Subscription.Type; kind == "stream.online" || kind == "stream.offline" {
				if id := es.channelIDForUser(frame.Payload.Event.BroadcasterUserID); id != "" {
					if kind == "stream.online" {
						m.logDiagnostic("info", "connection", id, "", "twitch_stream_online", "Twitch EventSub: получено событие начала эфира")
					} else {
						m.logDiagnostic("info", "connection", id, "", "twitch_stream_offline", "Twitch EventSub: получено событие окончания эфира")
					}
					m.forceCheck(id)
				}
			}
		case "session_reconnect":
			// Twitch transfers the existing subscriptions to this new connection.
			// Do not subscribe again: that would produce duplicates and can exhaust
			// EventSub subscription cost. The old socket stays open until welcome.
			nextURL := frame.Payload.Session.ReconnectURL
			if !validEventSubReconnectURL(nextURL) {
				return errors.New("Twitch вернул неверный адрес EventSub reconnect")
			}
			next, err := wsclient.Dial(ctx, nextURL, nil)
			if err != nil {
				return fmt.Errorf("EventSub reconnect: %w", err)
			}
			welcomeRaw, err := next.ReadWithIdleTimeout(ctx, 15*time.Second)
			if err != nil {
				_ = next.Close()
				return fmt.Errorf("EventSub welcome: %w", err)
			}
			welcome, err := parseEventSubFrame(welcomeRaw)
			if err != nil || welcome.Metadata.Kind != "session_welcome" || welcome.Payload.Session.ID == "" {
				_ = next.Close()
				return errors.New("EventSub reconnect не прислал session_welcome")
			}
			readTimeout = eventSubReadTimeout(welcome.Payload.Session.KeepaliveTimeoutSeconds, readTimeout)
			activeMu.Lock()
			old := active
			active = next
			activeMu.Unlock()
			socket = next
			es.mu.Lock()
			es.status.LastConnected = time.Now()
			es.status.LastHeartbeat = es.status.LastConnected
			es.mu.Unlock()
			_ = old.Close()
		case "revocation":
			return errors.New("Twitch отозвал EventSub подписку")
		}
	}
	return ctx.Err()
}

// The active WebSocket can remain healthy long after its OAuth expires;
// periodic validation keeps credentials fresh for resubscription and chat.
func (es *eventSubService) validatePeriodically(ctx context.Context) {
	delay := 10 * time.Minute
	failures := 0
	for sleepContext(ctx, delay) {
		es.mu.RLock()
		active := es.status.Active && es.creds.Access != "" && !es.creds.ReauthorizationRequired
		before := es.creds
		es.mu.RUnlock()
		delay = 10 * time.Minute
		if !active {
			failures = 0
			continue
		} // Run handles disconnected sessions.
		validationCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := es.validateCredentials(validationCtx)
		cancel()
		if err == nil {
			failures = 0
			continue
		}
		es.mu.Lock()
		if es.creds == before && es.status.Active && !es.creds.ReauthorizationRequired {
			// Keep the working socket and its subscriptions alive while OAuth
			// recovers. A failed refresh must not masquerade as a healthy account.
			failures++
			delay = oauthRetryDelay(failures)
			es.status.Error = shortError(err)
			es.status.RetryAt = time.Now().Add(delay)
		}
		es.mu.Unlock()
	}
}

// Retry warnings are useful for diagnostics, but a stable outage should never
// produce thousands of identical entries. New reasons are emitted at once;
// unchanged transient errors are summarized at most once per hour.
type retryWarningLimiter struct {
	lastReason string
	lastAt     time.Time
	suppressed int
}

func (l *retryWarningLimiter) changed(now time.Time, reason string) (bool, int) {
	if reason == l.lastReason && !l.lastAt.IsZero() && now.Sub(l.lastAt) < time.Hour {
		l.suppressed++
		return false, 0
	}
	suppressed := l.suppressed
	l.lastReason, l.lastAt, l.suppressed = reason, now, 0
	return true, suppressed
}
func (l *retryWarningLimiter) reset() {
	*l = retryWarningLimiter{}
}

// Do not spin on an ambiguous 400, or assume a temporary outage revoked
// the account. A fresh device authorization interrupts even the longest wait.
func oauthRetryDelay(failures int) time.Duration {
	delay := 30 * time.Second
	for failures > 1 && delay < 15*time.Minute {
		delay *= 2
		failures--
	}
	return min(delay, 15*time.Minute)
}
func (es *eventSubService) waitOAuthRetry(ctx context.Context, old eventSubToken, delay time.Duration) bool {
	for delay > 0 && es.credentials() == old {
		step := min(delay, 3*time.Second)
		if !sleepContext(ctx, step) {
			return false
		}
		delay -= step
	}
	return ctx.Err() == nil
}

func (es *eventSubService) Run(ctx context.Context, m *Manager) {
	var failures int
	var previous eventSubToken
	go es.validatePeriodically(ctx)
	var oauthRetries, socketRetries retryWarningLimiter
	for ctx.Err() == nil {
		creds := es.credentials()
		if creds != previous {
			failures = 0
			previous = creds
		}
		// Twitch has rejected these refresh credentials. Do not keep calling
		// Twitch every 30 seconds or flood the journal after a restart. A
		// completed new device flow replaces the marker and wakes this loop.
		if creds.ReauthorizationRequired {
			if !sleepContext(ctx, 3*time.Second) {
				return
			}
			continue
		}
		if creds.Access == "" || creds.ClientID == "" {
			if !sleepContext(ctx, 3*time.Second) {
				return
			}
			continue
		}
		// Validate cached credentials on startup and once an hour. On 401,
		// validateCredentials rotates the token and commits it before resubscribing.
		validateCtx, validateCancel := context.WithTimeout(ctx, 15*time.Second)
		validationErr := es.validateCredentials(validateCtx)
		validateCancel()
		if validationErr != nil {
			if errors.Is(validationErr, errEventSubReauthorizationRequired) {
				// Terminal failure: one actionable event, no automated retry until
				// a new authorization succeeds. The state is durable on disk.
				m.logDiagnostic("error", "connection", "", "", "eventsub_reauthorization_required", "Twitch EventSub: refresh token отклонён. Открой Настройки → Аккаунт Twitch → Подключить заново. Автоматические попытки остановлены; обычная запись стримов продолжится.")
				es.putError(validationErr)
				continue
			}
			failures++
			delay := oauthRetryDelay(failures)
			if ok, skipped := oauthRetries.changed(time.Now(), shortError(validationErr)); ok {
				m.logDiagnostic("warning", "connection", "", "", "eventsub_oauth_retry", "Twitch EventSub: временная ошибка проверки OAuth: %s; повтор через %s (пропущено одинаковых предупреждений: %d)", shortError(validationErr), delay, skipped)
			}
			es.mu.Lock()
			if es.creds == creds {
				es.status.Error = shortError(validationErr)
				es.status.WaitingChannels = false
				es.status.RetryAt = time.Now().Add(delay)
			}
			es.mu.Unlock()
			if !es.waitOAuthRetry(ctx, creds, delay) {
				return
			}
			continue
		}
		failures = 0
		if oauthRetries.lastReason != "" {
			m.logDiagnostic("info", "connection", "", "", "eventsub_oauth_recovered", "Twitch EventSub: проверка OAuth восстановилась, временная ошибка устранена")
			oauthRetries.reset()
		}
		creds = es.credentials()
		es.mu.Lock()
		liveCtx, stop := context.WithCancel(ctx)
		es.liveCancel = stop
		es.mu.Unlock()
		err := es.runSocket(liveCtx, m, creds)
		// Capture the *reason* the socket exited BEFORE cancelling the
		// context for cleanup. Previously stop() ran first, so liveCtx.Err()
		// was always non-nil and all real network/auth errors were silently
		// mistaken for an intentional reconfiguration. This caused a tight
		// reconnect loop without the required warning or backoff.
		cancelledExternally := liveCtx.Err() != nil
		stop()
		es.mu.Lock()
		es.liveCancel = nil
		current := es.creds.Access
		es.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		// Reconfigure/logout cancels only the active socket. Reconnect
		// immediately with fresh channel subscriptions, without a false error.
		if cancelledExternally {
			continue
		}
		// Manual logout or account replacement is not a connection failure.
		if current != creds.Access {
			continue
		}
		// Helix owns the single 401 refresh/retry. Do not rotate the
		// one-time public refresh token a second time from the event loop.
		if errors.Is(err, errEventSubNoChannels) {
			es.mu.Lock()
			es.status.WaitingChannels = true
			es.status.Error = ""
			es.status.Expected = 0
			es.mu.Unlock()
		} else if err != nil {
			if errors.Is(err, errEventSubIncomplete) {
				m.logDiagnostic("info", "connection", "", "", "eventsub_partial_repair", "Twitch EventSub: выполняется восстановление отсутствующих подписок")
				// This is controlled maintenance, not an OAuth or socket failure.
				if !sleepContext(ctx, 2*time.Second) {
					return
				}
				continue
			}
			if errors.Is(err, errEventSubReauthorizationRequired) {
				m.logDiagnostic("error", "connection", "", "", "eventsub_reauthorization_required", "Twitch EventSub: refresh token отклонён при создании подписки. Подключи аккаунт заново в Настройки → Аккаунт Twitch. Автоматические попытки остановлены.")
				es.putError(err)
				continue
			}
			if ok, skipped := socketRetries.changed(time.Now(), shortError(err)); ok {
				m.logDiagnostic("warning", "connection", "", "", "eventsub_socket_retry", "Twitch EventSub: соединение или подписки прерваны: %s; повтор через 10 секунд (пропущено одинаковых предупреждений: %d)", shortError(err), skipped)
			}
			es.putError(err)
		} else if socketRetries.lastReason != "" {
			socketRetries.reset()
		}
		if !sleepContext(ctx, 10*time.Second) {
			return
		}
	}
}
