package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
	"github.com/0xDive/jeyvo/internal/twitchchat"
	"github.com/0xDive/jeyvo/internal/wsclient"
)

var twitchIRCURL = "wss://irc-ws.chat.twitch.tv:443"

// IRC authentication failures are distinct from transient socket failures:
// they can be resolved by a rotated EventSub OAuth token.
var errTwitchIRCAuth = errors.New("Twitch IRC отклонил авторизацию")

// Twitch may request a graceful IRC RECONNECT for maintenance while keeping
// the current TCP connection open. Waiting for EOF loses chat unnecessarily.
var errTwitchIRCReconnect = errors.New("Twitch IRC запросил переподключение")

// A temporary OAuth, DNS or network failure must not permanently stop chat
// archiving for an otherwise healthy video capture. Limit retries/log volume.
func chatRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := 5 * time.Second
	for i := 1; i < attempt && delay < time.Minute; i++ {
		delay *= 2
	}
	if delay > time.Minute {
		delay = time.Minute
	}
	return delay
}

func waitForChatCredentials(ctx context.Context, authenticate func(context.Context) (eventSubToken, error),
	wait func(context.Context, time.Duration) bool, warn func(error, time.Duration)) (eventSubToken, bool) {
	for attempt := 1; ctx.Err() == nil; attempt++ {
		creds, err := authenticate(ctx)
		if ctx.Err() != nil {
			break
		}
		if err == nil && creds.Access != "" && creds.User != "" {
			return creds, true
		}
		if err == nil {
			err = errors.New("Twitch OAuth не содержит действующего логина или токена")
		}
		delay := chatRetryDelay(attempt)
		if attempt == 1 || attempt%6 == 0 {
			warn(err, delay)
		}
		if !wait(ctx, delay) {
			break
		}
	}
	return eventSubToken{}, false
}

func (es *eventSubService) twitchSelfLogin(ctx context.Context) (eventSubToken, error) {
	creds := es.credentials()
	if creds.ReauthorizationRequired {
		return creds, errEventSubReauthorizationRequired
	}
	if creds.Access == "" {
		return creds, errors.New("для записи чата подключите официальный Twitch EventSub OAuth")
	}
	if creds.User != "" {
		return creds, nil
	}
	resp, err := es.helix(ctx, creds, "GET", "/users", nil)
	if err != nil {
		return creds, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return creds, fmt.Errorf("Twitch Helix: HTTP %d", resp.StatusCode)
	}
	var result struct {
		Data []struct {
			Login string `json:"login"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return creds, err
	}
	if len(result.Data) == 0 || result.Data[0].Login == "" {
		return creds, errors.New("не удалось получить Twitch login")
	}
	creds.User = result.Data[0].Login
	es.mu.Lock()
	defer es.mu.Unlock()
	// Refresh can replace a token while /helix/users is in flight. Never
	// persist the obsolete token or clobber the refreshed credentials.
	if es.creds.Access != creds.Access {
		return es.creds, nil
	}
	next := es.creds
	next.User = creds.User
	serialized, err := json.Marshal(next)
	if err != nil {
		return creds, err
	}
	if err := writeEventSubPrivate(es.file, serialized); err != nil {
		return creds, err
	}
	es.creds = next
	es.status.User = next.User
	return next, nil
}

// Each enabled stream gets its own chat file. This runs independently of the
// HLS capture loop; IRC failures never interrupt recording video.
func (m *Manager) recordChat(ctx context.Context, rec Record, ch Channel) {
	if m.eventsub == nil || !ch.Profile.ChatEnabled {
		return
	}
	slug := twitchLoginFromChannel(ch)
	if slug == "" {
		return
	}
	m.setChatArchiveStatus(ch.ID, rec.ID, "waiting_oauth", nil)
	defer m.setChatArchiveStatus(ch.ID, rec.ID, "stopped", nil)
	defer func() {
		if r := recover(); r != nil {
			m.logEvent("error", "Twitch чат %s: внутренняя ошибка", ch.Name)
		}
	}()
	file, err := os.OpenFile(rec.ChatFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		m.logEvent("warning", "Чат %s: не открыть архив: %s", ch.Name, shortError(err))
		return
	}
	defer file.Close()
	dedup := map[string]bool{}
	connectionFailures := 0
	for ctx.Err() == nil {
		m.setChatArchiveStatus(ch.ID, rec.ID, "waiting_oauth", nil)
		creds, ok := waitForChatCredentials(ctx, m.eventsub.twitchSelfLogin, sleepContext, func(err error, delay time.Duration) {
			if errors.Is(err, errEventSubReauthorizationRequired) {
				return
			} // EventSub already reports the required action once.
			m.logEvent("warning", "Чат %s: OAuth недоступен (%s); повтор через %s", ch.Name, shortError(err), delay)
		})
		if !ok {
			return
		}
		connectedAt := time.Now()
		m.setChatArchiveStatus(ch.ID, rec.ID, "connecting", nil)
		err := m.readIRCChat(ctx, creds, slug, rec.StartedAt, file, dedup,
			func() { m.setChatArchiveStatus(ch.ID, rec.ID, "connected", nil) },
			func() { m.markChatArchiveMessage(ch.ID, rec.ID) })
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errTwitchIRCReconnect) {
			// This is a Twitch maintenance instruction, not an authentication
			// failure. Rejoin promptly, without incrementing exponential backoff.
			connectionFailures = 0
			m.setChatArchiveStatus(ch.ID, rec.ID, "retrying", err)
			if !sleepContext(ctx, time.Second) {
				return
			}
			continue
		}
		if errors.Is(err, errTwitchIRCAuth) {
			// IRC can reject a token between scheduled EventSub validations.
			// Refresh it now; the next connection uses the rotated credentials.
			if refreshErr := m.eventsub.refresh(ctx, creds); refreshErr != nil {
				m.logEvent("warning", "Чат %s: переподключите EventSub, если OAuth не восстановится: %s", ch.Name, shortError(refreshErr))
			}
		}
		if time.Since(connectedAt) >= time.Minute {
			connectionFailures = 0
		}
		connectionFailures++
		delay := chatRetryDelay(connectionFailures)
		m.setChatArchiveStatus(ch.ID, rec.ID, "retrying", err)
		if connectionFailures == 1 || connectionFailures%6 == 0 {
			m.logEvent("warning", "Чат %s: соединение прервано (%s); повтор через %s", ch.Name, shortError(err), delay)
		}
		if !sleepContext(ctx, delay) {
			return
		}
	}
}

// IRC may be connected at the TCP level but not yet joined to the requested
// channel. RPL_ENDOFNAMES and ROOMSTATE are both legitimate join evidence.
func twitchIRCJoined(line, slug string) bool {
	command := twitchIRCCommand(line)
	if command != "366" && command != "ROOMSTATE" {
		return false
	}
	for _, word := range strings.Fields(line) {
		if word == "#"+slug {
			return true
		}
	}
	return false
}

func twitchIRCAuthRejected(line string) bool {
	text := strings.ToLower(line)
	return strings.Contains(text, "login authentication failed") || strings.Contains(text, "improperly formatted auth")
}

func twitchIRCCommand(line string) string {
	fields := strings.Fields(line)
	i := 0
	if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
		i++
	}
	if i < len(fields) && strings.HasPrefix(fields[i], ":") {
		i++
	}
	if i >= len(fields) {
		return ""
	}
	return strings.ToUpper(fields[i])
}

func (m *Manager) readIRCChat(ctx context.Context, creds eventSubToken, slug string, started time.Time, file *os.File, dedup map[string]bool, onReady, onMessage func()) error {
	ws, err := wsclient.Dial(ctx, twitchIRCURL, nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	closeDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ws.Close()
		case <-closeDone:
		}
	}()
	defer close(closeDone)
	// Twitch chat can be silent for minutes, even during a live broadcast.
	// The default WebSocket 45s read timeout would forcibly disconnect a
	// perfectly healthy IRC session, silently dropping messages during retry.
	// Send IRC PING periodically and expect any server reply (including PONG).
	var lastReceived atomic.Int64
	lastReceived.Store(time.Now().UnixNano())
	heartbeatDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeatDone:
				return
			case <-ticker.C:
				if time.Since(time.Unix(0, lastReceived.Load())) > 140*time.Second {
					_ = ws.Close() // force reconnect on an unresponsive connection
					return
				}
				if err := ws.WriteText("PING :jeyvo\r\n"); err != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()
	defer close(heartbeatDone)
	for _, cmd := range []string{
		"CAP REQ :twitch.tv/tags twitch.tv/commands\r\n",
		"PASS oauth:" + creds.Access + "\r\n",
		"NICK " + strings.ToLower(creds.User) + "\r\n",
		"JOIN #" + slug + "\r\n",
	} {
		if err := ws.WriteText(cmd); err != nil {
			return err
		}
	}
	joined := false
	joinDeadline := time.Now().Add(40 * time.Second)
	for ctx.Err() == nil {
		readTimeout := 3 * time.Minute
		if !joined {
			// No welcome/join confirmation within 40 seconds is a broken IRC
			// session, even if the WebSocket handshake itself succeeded. Without
			// this, Jeyvo can show "chat recording" while saving nothing.
			readTimeout = time.Until(joinDeadline)
			if readTimeout <= 0 {
				return errors.New("Twitch IRC не подтвердил вход в канал за 40 секунд")
			}
		}
		frame, err := ws.ReadWithIdleTimeout(ctx, readTimeout)
		if err != nil {
			return err
		}
		lastReceived.Store(time.Now().UnixNano())
		for _, line := range strings.Split(string(frame), "\r\n") {
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "PING ") {
				_ = ws.WriteText(strings.Replace(line, "PING ", "PONG ", 1) + "\r\n")
				continue
			}
			if twitchIRCAuthRejected(line) {
				return fmt.Errorf("%w: проверь разрешение chat:read и OAuth", errTwitchIRCAuth)
			}
			if twitchIRCCommand(line) == "RECONNECT" {
				return errTwitchIRCReconnect
			}
			if !joined && twitchIRCJoined(line, slug) {
				joined = true
				if onReady != nil {
					onReady()
				}
			}
			msg, ok := twitchchat.ParsePrivmsg(line, slug)
			if !ok {
				continue
			}
			if !joined {
				joined = true
				if onReady != nil {
					onReady()
				}
			}
			if msg.ID != "" && dedup[msg.ID] {
				continue
			}
			if msg.ID != "" {
				dedup[msg.ID] = true
			}
			if len(dedup) > 2048 {
				clear(dedup)
			}
			msg.AtSeconds = msg.Timestamp.Sub(started).Seconds()
			if msg.AtSeconds < 0 {
				msg.AtSeconds = 0
			}
			b, _ := json.Marshal(msg)
			stat, err := file.Stat()
			if err != nil {
				return err
			}
			if stat.Size()+int64(len(b)) > 1<<30 {
				return errors.New("достигнут лимит архива чата 1 ГиБ")
			}
			if _, err := file.Write(append(b, '\n')); err != nil {
				return err
			}
			if onMessage != nil {
				onMessage()
			}
		}
	}
	return ctx.Err()
}

func writeEventSubPrivate(path string, contents []byte) error {
	return privatefile.Write(path, contents)
}
