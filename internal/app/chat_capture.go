package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0xDive/jeyvo/internal/twitchchat"
	"github.com/0xDive/jeyvo/internal/wsclient"
)

const twitchIRCURL = "wss://irc-ws.chat.twitch.tv:443"

// Only a server login rejection can trigger the optional account fallback.
var errTwitchIRCAuth = errors.New("Twitch IRC отклонил авторизацию")

// Twitch may request a graceful IRC RECONNECT for maintenance while keeping
// the current TCP connection open. Waiting for EOF loses chat unnecessarily.
var errTwitchIRCReconnect = errors.New("Twitch IRC запросил переподключение")

// A temporary DNS or network failure must not permanently stop chat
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

type ircSocket interface {
	WriteText(string) error
	ReadWithIdleTimeout(context.Context, time.Duration) ([]byte, error)
	Close() error
}

type ircLogin struct {
	nick, access string
}

func (login ircLogin) mode() string {
	if login.access != "" {
		return "oauth"
	}
	return "guest"
}

// Public chat is read-only. Only consult already available credentials if
// Twitch explicitly declines a guest login. Never wait for Helix or rotate
// a token from the recorder, even when EventSub is offline.
func (m *Manager) ircAccount() (ircLogin, bool) {
	if m.eventsub == nil {
		return ircLogin{}, false
	}
	c := m.eventsub.credentials()
	if c.ReauthorizationRequired || c.User == "" || c.Access == "" ||
		(!c.ExpiresAt.IsZero() && !c.ExpiresAt.After(time.Now())) {
		return ircLogin{}, false
	}
	return ircLogin{nick: strings.ToLower(c.User), access: c.Access}, true
}

// Each enabled stream gets its own chat file. This runs independently of the
// HLS capture loop; IRC failures never interrupt recording video.
func (m *Manager) recordChat(ctx context.Context, rec Record, ch Channel) {
	m.recordChatWithDial(ctx, rec, ch, func(ctx context.Context) (ircSocket, error) {
		return wsclient.Dial(ctx, twitchIRCURL, nil)
	})
}

func (m *Manager) recordChatWithDial(ctx context.Context, rec Record, ch Channel, dial func(context.Context) (ircSocket, error)) {
	if ctx.Err() != nil || !ch.Profile.ChatEnabled {
		return
	}
	slug := twitchLoginFromChannel(ch)
	if slug == "" {
		return
	}
	defer m.setChatArchiveStatus(ch.ID, rec.ID, "stopped", "", nil)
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
		connectedAt := time.Now()
		connect := func(login ircLogin) error {
			m.setChatArchiveStatus(ch.ID, rec.ID, "connecting", login.mode(), nil)
			ws, err := dial(ctx)
			if err != nil {
				return err
			}
			return readIRCChat(ctx, ws, login, slug, rec.StartedAt, file, dedup,
				func() { m.setChatArchiveStatus(ch.ID, rec.ID, "connected", login.mode(), nil) },
				func() { m.markChatArchiveMessage(ch.ID, rec.ID) })
		}
		guest := ircLogin{nick: fmt.Sprintf("justinfan%d", 100000+rand.IntN(900000))}
		err := connect(guest)
		if errors.Is(err, errTwitchIRCAuth) && ctx.Err() == nil {
			if account, ok := m.ircAccount(); ok {
				err = connect(account)
			} else {
				err = errors.New("Twitch IRC отклонил гостевой вход, доступная авторизация Twitch отсутствует")
			}
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errTwitchIRCReconnect) {
			// This is a Twitch maintenance instruction, not an authentication
			// failure. Rejoin promptly, without incrementing exponential backoff.
			connectionFailures = 0
			m.setChatArchiveStatus(ch.ID, rec.ID, "retrying", "", err)
			if !sleepContext(ctx, time.Second) {
				return
			}
			continue
		}
		if time.Since(connectedAt) >= time.Minute {
			connectionFailures = 0
		}
		connectionFailures++
		delay := chatRetryDelay(connectionFailures)
		m.setChatArchiveStatus(ch.ID, rec.ID, "retrying", "", err)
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
	if twitchIRCCommand(line) != "NOTICE" {
		return false
	}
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

func readIRCChat(ctx context.Context, ws ircSocket, login ircLogin, slug string, started time.Time, file *os.File, dedup map[string]bool, onReady, onMessage func()) error {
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
	commands := []string{"CAP REQ :twitch.tv/tags twitch.tv/commands\r\n"}
	if login.access != "" {
		commands = append(commands, "PASS oauth:"+login.access+"\r\n")
	}
	commands = append(commands, "NICK "+login.nick+"\r\n", "JOIN #"+slug+"\r\n")
	for _, cmd := range commands {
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
			if !joined && twitchIRCAuthRejected(line) {
				return errTwitchIRCAuth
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
