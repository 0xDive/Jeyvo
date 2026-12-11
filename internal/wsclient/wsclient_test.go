package wsclient

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecureWebSocketHandshakeAndFrames(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if got := r.Header.Get("Upgrade"); !strings.EqualFold(got, "websocket") {
			t.Errorf("upgrade: %s", got)
		}
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
		_ = buf.Flush()
		_, _ = conn.Write([]byte{0x89, 2, 'o', 'k'}) // PING
		_, _ = conn.Write([]byte{0x81, 5, 'h', 'e', 'l', 'l', 'o'})
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		rd := bufio.NewReader(conn)
		header := make([]byte, 2)
		_, err = rd.Read(header)
		if err != nil {
			t.Error(err)
			return
		}
		if header[0] != 0x8a || header[1]&0x80 == 0 {
			t.Errorf("expected client-masked PONG, got %x", header)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := Dial(ctx, "wss"+strings.TrimPrefix(srv.URL, "https"), srv.Client().Transport.(*http.Transport).TLSClientConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("message: %q", data)
	}
}
func TestRejectNonWSS(t *testing.T) {
	if _, err := Dial(context.Background(), "ws://example.com", nil); err == nil {
		t.Fatal("insecure socket allowed")
	}
}
