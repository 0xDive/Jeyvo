package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Firefox and Zen (Gecko) provide WebDriver BiDi at ws://127.0.0.1:PORT/session.
// This client only fetches the Twitch auth-token from a disposable login profile.
// It does not attach to a user's existing browser or enumerate their other cookies.
type geckoBiDiClient struct {
	conn   net.Conn
	reader *bufio.Reader
	id     int
}

func freeLocalPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

func openGeckoBiDi(ctx context.Context, port int) (*geckoBiDiClient, error) {
	if port <= 0 || port > 65535 {
		return nil, errors.New("некорректный порт Firefox")
	}
	u, _ := url.Parse("ws://127.0.0.1:" + strconv.Itoa(port) + "/session")
	conn, reader, err := dialCDP(ctx, u) // RFC 6455 handshake shared with Chromium
	if err != nil {
		return nil, err
	}
	b := &geckoBiDiClient{conn: conn, reader: reader}
	if err := b.call(ctx, "session.new", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{}}}, nil); err != nil {
		conn.Close()
		return nil, err
	}
	return b, nil
}

func (b *geckoBiDiClient) close() {
	if b != nil && b.conn != nil {
		_ = b.conn.Close()
	}
}

// Only one call at a time: WebSocket messages are matched by RPC id.
func (b *geckoBiDiClient) call(ctx context.Context, method string, params any, result any) error {
	b.id++
	id := b.id
	payload, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := b.conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err := writeWebSocketFrame(b.conn, 1, payload); err != nil {
		return err
	}
	for i := 0; i < 32; i++ {
		op, data, err := readWebSocketFrame(b.reader)
		if err != nil {
			return err
		}
		switch op {
		case 8:
			return errors.New("Firefox закрыл WebDriver BiDi")
		case 9:
			if err := writeWebSocketFrame(b.conn, 10, data); err != nil {
				return err
			}
			continue
		case 1, 2:
		default:
			continue
		}
		var response struct {
			ID     int             `json:"id"`
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(data, &response); err != nil || response.ID != id {
			continue
		}
		if response.Type != "success" {
			return fmt.Errorf("Firefox отклонил команду %s", method)
		}
		if result != nil && len(response.Result) != 0 {
			return json.Unmarshal(response.Result, result)
		}
		return nil
	}
	return errors.New("Firefox не ответил на команду")
}

func (b *geckoBiDiClient) twitchCookie(ctx context.Context) (string, error) {
	var result struct {
		Cookies []struct {
			Name   string `json:"name"`
			Domain string `json:"domain"`
			Value  struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"value"`
		} `json:"cookies"`
	}
	// Important: only request the Twitch cookie, not the entire cookie jar.
	if err := b.call(ctx, "storage.getCookies", map[string]any{"filter": map[string]string{"name": "auth-token"}}, &result); err != nil {
		return "", err
	}
	for _, c := range result.Cookies {
		if c.Name != "auth-token" || c.Value.Type != "string" {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if domain != "twitch.tv" && domain != "www.twitch.tv" {
			continue
		}
		token := tokenFromWebCookie(c.Value.Value)
		if twitchSessionTokenPattern.MatchString(token) {
			return token, nil
		}
	}
	return "", nil
}

// Convenience for isolated checks; the monitor keeps one persistent BiDi
// session so it doesn't create an automation session every two seconds.
func readGeckoTwitchCookie(ctx context.Context, port int) (string, error) {
	bidi, err := openGeckoBiDi(ctx, port)
	if err != nil {
		return "", err
	}
	defer bidi.close()
	return bidi.twitchCookie(ctx)
}
