// Package wsclient provides a small, bounded, TLS-only WebSocket client.
// It uses Go's standard library, preserving dependency-free cross-builds.
package wsclient

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const maxMessage = 2 << 20

type Conn struct {
	net.Conn
	in      *bufio.Reader
	writeMu sync.Mutex
}

func Dial(ctx context.Context, address string, tlsConfig *tls.Config) (*Conn, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("WebSocket: требуется wss URL")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if tlsConfig != nil {
		cfg = tlsConfig.Clone()
	}
	if cfg.ServerName == "" {
		cfg.ServerName = u.Hostname()
	}
	encrypted := tls.Client(conn, cfg)
	_ = encrypted.SetDeadline(time.Now().Add(15 * time.Second))
	if err = encrypted.HandshakeContext(ctx); err != nil {
		_ = encrypted.Close()
		return nil, err
	}
	secret := make([]byte, 16)
	if _, err = rand.Read(secret); err != nil {
		_ = encrypted.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(secret)
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	host := u.Host
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nUser-Agent: Jeyvo\r\n\r\n", path, host, key)
	if _, err = io.WriteString(encrypted, req); err != nil {
		_ = encrypted.Close()
		return nil, err
	}
	reader := bufio.NewReader(encrypted)
	res, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
	if err != nil {
		_ = encrypted.Close()
		return nil, err
	}
	defer res.Body.Close()
	expectedHash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expected := base64.StdEncoding.EncodeToString(expectedHash[:])
	if res.StatusCode != 101 || !strings.EqualFold(res.Header.Get("Upgrade"), "websocket") || res.Header.Get("Sec-WebSocket-Accept") != expected || !strings.Contains(strings.ToLower(res.Header.Get("Connection")), "upgrade") {
		_ = encrypted.Close()
		return nil, fmt.Errorf("WebSocket: некорректный ответ сервера (%d)", res.StatusCode)
	}
	_ = encrypted.SetDeadline(time.Time{})
	return &Conn{Conn: encrypted, in: reader}, nil
}

// Read returns one complete text message. Fragmented frames, pings and pongs
// are handled according to RFC 6455. Unbounded frame allocations are rejected.
func (c *Conn) Read(ctx context.Context) ([]byte, error) {
	return c.ReadWithIdleTimeout(ctx, 45*time.Second)
}

// ReadWithIdleTimeout is for protocols such as IRC which can legitimately be
// quiet longer than EventSub's keepalive interval. A deadline still protects
// against indefinitely stalled TCP sessions.
func (c *Conn) ReadWithIdleTimeout(ctx context.Context, idleTimeout time.Duration) ([]byte, error) {
	if idleTimeout <= 0 {
		idleTimeout = 45 * time.Second
	}
	var collected []byte
	fragmented := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_ = c.Conn.SetReadDeadline(time.Now().Add(idleTimeout))
		var head [2]byte
		if _, err := io.ReadFull(c.in, head[:]); err != nil {
			return nil, err
		}
		if head[0]&0x70 != 0 || head[1]&0x80 != 0 {
			return nil, errors.New("WebSocket: некорректный фрейм сервера")
		}
		opcode := head[0] & 0x0f
		fin := head[0]&0x80 != 0
		size := uint64(head[1] & 0x7f)
		switch size {
		case 126:
			var n uint16
			if err := binary.Read(c.in, binary.BigEndian, &n); err != nil {
				return nil, err
			}
			size = uint64(n)
		case 127:
			if err := binary.Read(c.in, binary.BigEndian, &size); err != nil {
				return nil, err
			}
		}
		if size > maxMessage || size+uint64(len(collected)) > maxMessage {
			return nil, errors.New("WebSocket: слишком длинное сообщение")
		}
		if opcode >= 8 && (!fin || size > 125) {
			return nil, errors.New("WebSocket: некорректный control frame")
		}
		data := make([]byte, int(size))
		if _, err := io.ReadFull(c.in, data); err != nil {
			return nil, err
		}
		switch opcode {
		case 8:
			return nil, io.EOF
		case 9:
			if err := c.writeFrame(10, data); err != nil {
				return nil, err
			}
			continue
		case 10:
			continue
		case 1:
			if fragmented {
				return nil, errors.New("WebSocket: вложенный фрейм")
			}
			collected = append(collected, data...)
			if fin {
				return collected, nil
			}
			fragmented = true
		case 0:
			if !fragmented {
				return nil, errors.New("WebSocket: неожиданный continuation")
			}
			collected = append(collected, data...)
			if fin {
				return collected, nil
			}
		default:
			return nil, fmt.Errorf("WebSocket: неподдерживаемый opcode %d", opcode)
		}
	}
}

func (c *Conn) WriteText(text string) error {
	if len(text) > maxMessage {
		return errors.New("слишком длинное сообщение")
	}
	return c.writeFrame(1, []byte(text))
}
func (c *Conn) writeFrame(opcode byte, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	header := []byte{0x80 | opcode, 0x80}
	n := len(data)
	if n < 126 {
		header[1] |= byte(n)
	} else if n < 65536 {
		header[1] |= 126
		header = binary.BigEndian.AppendUint16(header, uint16(n))
	} else {
		header[1] |= 127
		header = binary.BigEndian.AppendUint64(header, uint64(n))
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header = append(header, mask...)
	masked := make([]byte, n)
	for i := range data {
		masked[i] = data[i] ^ mask[i%4]
	}
	_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Conn.Write(header); err != nil {
		return err
	}
	_, err := c.Conn.Write(masked)
	return err
}
