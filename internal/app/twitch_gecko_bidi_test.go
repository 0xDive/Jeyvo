package app

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func bidiFixture(t *testing.T, domain string) (*httptest.Server, int) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/session" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" {
			t.Error("unexpected WebSocket Origin")
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		hash := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(hash[:]))
		if err := buf.Flush(); err != nil {
			t.Error(err)
			return
		}
		for i := 0; i < 2; i++ {
			op, data, err := readWebSocketFrame(buf)
			if err != nil {
				t.Error(err)
				return
			}
			if op != 1 {
				t.Errorf("bad WS opcode %d", op)
				return
			}
			var request struct {
				ID     int             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(data, &request); err != nil {
				t.Error(err)
				return
			}
			var reply []byte
			switch request.Method {
			case "session.new":
				reply = []byte(fmt.Sprintf(`{"id":%d,"type":"success","result":{"sessionId":"123","capabilities":{}}}`, request.ID))
			case "storage.getCookies":
				if !bytes.Contains(request.Params, []byte(`"auth-token"`)) {
					t.Errorf("cookie filter missing: %s", request.Params)
				}
				reply = []byte(fmt.Sprintf(`{"id":%d,"type":"success","result":{"cookies":[{"name":"auth-token","domain":%q,"value":{"type":"string","value":%q}}]}}`, request.ID, domain, testBrowserToken))
			default:
				t.Errorf("unexpected BiDi command %s", request.Method)
				return
			}
			// Small unmasked server frame (RFC 6455).
			if len(reply) <= 125 {
				conn.Write(append([]byte{0x81, byte(len(reply))}, reply...))
			} else {
				conn.Write(append([]byte{0x81, 126, byte(len(reply) >> 8), byte(len(reply))}, reply...))
			}
		}
	}))
	u, _ := url.Parse(s.URL)
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	return s, p
}

func TestGeckoBiDiReadsOnlyTwitchCookie(t *testing.T) {
	s, port := bidiFixture(t, ".twitch.tv")
	defer s.Close()
	token, err := readGeckoTwitchCookie(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	if token != testBrowserToken {
		t.Fatal("Twitch auth-token not detected")
	}
}

func TestGeckoBiDiRejectsUnrelatedCookie(t *testing.T) {
	s, port := bidiFixture(t, "evil.example")
	defer s.Close()
	token, err := readGeckoTwitchCookie(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		t.Fatal("Cookie from unrelated host was accepted")
	}
}

func TestTwitchLoginBrowserSelection(t *testing.T) {
	for _, value := range []string{"auto", "zen", "firefox", "chrome", "edge", "chromium"} {
		if !supportedTwitchBrowser(value) {
			t.Errorf("not supported: %s", value)
		}
	}
	if supportedTwitchBrowser("bad;browser") {
		t.Fatal("arbitrary browser is allowed")
	}
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "zen")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("JEYVO_BROWSER", "")
	selected, err := findTwitchLoginBrowser("zen")
	if err != nil {
		t.Fatal(err)
	}
	if selected.Engine != "gecko" || selected.Name != "zen" || !strings.Contains(selected.Executable, "zen") {
		t.Fatalf("wrong engine %+v", selected)
	}
	selected, err = findTwitchLoginBrowser("auto")
	if err != nil || selected.Name != "zen" {
		t.Fatalf("auto selection %+v %v", selected, err)
	}
}
