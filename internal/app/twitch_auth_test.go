package app

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
	"github.com/0xDive/jeyvo/internal/webui"
)

const testBrowserToken = "twitchtestwebtokensecret0123456789"

func mockValidateServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/validate" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "OAuth "+testBrowserToken {
			w.WriteHeader(401)
			return
		}
		fmt.Fprintf(w, `{"client_id":%q,"login":"viewername","user_id":"789","expires_in":3600}`, twitchClientID)
	}))
}

func TestTwitchAuthStoreAndNeverExposeToken(t *testing.T) {
	valid := mockValidateServer(t)
	defer valid.Close()
	original := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = original }()
	root := t.TempDir()
	client := &http.Client{Timeout: 3 * time.Second}
	a, err := newTwitchAuth(root, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	status := a.Status()
	if !status.Connected || status.Login != "viewername" || status.Playback != "unknown" {
		t.Fatalf("unexpected status: %+v", status)
	}
	jsonStatus, _ := json.Marshal(status)
	if bytes.Contains(jsonStatus, []byte(testBrowserToken)) {
		t.Fatal("Token leaked in status")
	}
	b, err := privatefile.Read(filepath.Join(root, "twitch_session.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(testBrowserToken)) {
		t.Fatal("token file missing")
	}
	if runtime.GOOS != "windows" {
		stat, _ := os.Stat(filepath.Join(root, "twitch_session.json"))
		if stat.Mode().Perm() != 0600 {
			t.Fatalf("token file permissions: %v", stat.Mode())
		}
	}
	a2, err := newTwitchAuth(root, client)
	if err != nil {
		t.Fatal(err)
	}
	if a2.token() != testBrowserToken {
		t.Fatal("restart failed to load token")
	}
	if err = a2.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if a2.token() != "" {
		t.Fatal("token survives logout")
	}
	if _, err = os.Stat(filepath.Join(root, "twitch_session.json")); !os.IsNotExist(err) {
		t.Fatalf("logout left token file: %v", err)
	}
}

func TestTwitchAuthRejectsThirdPartyOAuthAndInvalid(t *testing.T) {
	orig := twitchValidateEndpoint
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"client_id":"my-other-client-id","login":"test","user_id":"12","expires_in":3600}`)
	}))
	defer server.Close()
	twitchValidateEndpoint = server.URL
	defer func() { twitchValidateEndpoint = orig }()
	a, _ := newTwitchAuth(t.TempDir(), server.Client())
	if _, err := a.Import(context.Background(), testBrowserToken); err == nil || !strings.Contains(err.Error(), "стороннего") {
		t.Fatalf("expected rejection, got: %v", err)
	}
	if a.Status().Connected {
		t.Fatal("incorrect token saved")
	}
	if _, err := a.Import(context.Background(), "bad\r\nAuthorization: x"); err == nil {
		t.Fatal("invalid token accepted")
	}
}

func TestTwitchAuthenticatedGQLAndAnonymousFallback(t *testing.T) {
	valid := mockValidateServer(t)
	defer valid.Close()
	beforeValidate := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = beforeValidate }()
	a, _ := newTwitchAuth(t.TempDir(), valid.Client())
	if _, err := a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	var captured []string
	fallback := false
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Client-Id") != twitchClientID {
			t.Error("wrong playback client id")
		}
		token := r.Header.Get("Authorization")
		captured = append(captured, token)
		if token != "" && token != "OAuth "+testBrowserToken {
			t.Error("wrong authorization header")
		}
		if fallback && token != "" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"data":{"streamPlaybackAccessToken":{"value":"abc","signature":"def"}}}`)
	}))
	defer gql.Close()
	beforeGQL := twitchGQL
	twitchGQL = gql.URL
	defer func() { twitchGQL = beforeGQL }()
	info, err := twitchResolveWithAuth(context.Background(), gql.Client(), "https://twitch.tv/viewername", a)
	if err != nil || !info.Live {
		t.Fatalf("resolve failed: %v %+v", err, info)
	}
	if !strings.Contains(info.PlaylistURL, "usher.ttvnw.net") {
		t.Fatal("bad usher url")
	}
	if len(captured) != 1 || captured[0] != "OAuth "+testBrowserToken {
		t.Fatalf("missing authorized gql: %v", captured)
	}
	if st := a.Status(); st.Playback != "accepted" {
		t.Fatalf("status %+v", st)
	}
	captured = nil
	fallback = true
	info, err = twitchResolveWithAuth(context.Background(), gql.Client(), "https://twitch.tv/viewername", a)
	if err != nil || !info.Live {
		t.Fatalf("fallback failed: %v", err)
	}
	if len(captured) != 3 || captured[0] == "" || captured[1] == "" || captured[2] != "" {
		t.Fatalf("fallback did not omit token: %v", captured)
	}
	if st := a.Status(); st.Playback != "fallback" {
		t.Fatalf("status %+v", st)
	}
}

func TestTwitchAPIImportAndNoTokenLeak(t *testing.T) {
	valid := mockValidateServer(t)
	defer valid.Close()
	original := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = original }()
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, store, valid.Client())
	m.auth, _ = newTwitchAuth(root, valid.Client())
	defer func() { cancel(); m.wait() }()
	static := webui.Static()
	httpServer := httptest.NewServer(newHandler(store, m, valid.Client(), static))
	defer httpServer.Close()
	body, _ := json.Marshal(map[string]string{"token": testBrowserToken})
	req, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/api/twitch/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || bytes.Contains(raw, []byte(testBrowserToken)) {
		t.Fatalf("API leaked token / failed: %d %s", resp.StatusCode, raw)
	}
	for _, p := range []string{"/api/state", "/api/twitch/session"} {
		resp, err = httpServer.Client().Get(httpServer.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if bytes.Contains(raw, []byte(testBrowserToken)) {
			t.Fatalf("API leaked secret on %s", p)
		}
		if !bytes.Contains(raw, []byte("viewername")) {
			t.Fatalf("user missing on %s", p)
		}
	}
	req, _ = http.NewRequest(http.MethodPost, httpServer.URL+"/api/twitch/logout", strings.NewReader("{}"))
	req.Header.Set("Origin", "http://evil.test")
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross origin request accepted: %d", resp.StatusCode)
	}
	if !m.auth.Status().Connected {
		t.Fatal("CSRF logout bypass")
	}
}

func TestTwitchCDPWebSocketFrames(t *testing.T) {
	payload := []byte(`{"id":1,"method":"Network.getCookies"}`)
	var b bytes.Buffer
	if err := writeWebSocketFrame(&b, 1, payload); err != nil {
		t.Fatal(err)
	}
	kind, data, err := readWebSocketFrame(&b)
	if err != nil || kind != 1 || !bytes.Equal(data, payload) {
		t.Fatalf("invalid masked websocket frame: %v %s", err, data)
	}
	// Unmasked server frame.
	buf := bytes.NewBuffer([]byte{0x81, 0x02, 'O', 'K'})
	kind, data, err = readWebSocketFrame(buf)
	if err != nil || kind != 1 || string(data) != "OK" {
		t.Fatalf("invalid server websocket frame: %v %q", err, data)
	}
}

// No live Twitch credentials or Internet access are needed for these tests.
func TestTwitchCDPInvalidHost(t *testing.T) {
	_, err := twitchCookieViaCDP(context.Background(), "ws://evil.test:1234/devtools/page/1234", 1234)
	if err == nil {
		t.Fatal("remote websocket must not be contacted")
	}
	_, err = twitchCookieViaCDP(context.Background(), "ws://127.0.0.1:1235/devtools/page/1234", 1234)
	if err == nil {
		t.Fatal("unrelated local port must be rejected")
	}
}

func TestTwitchCDPDialHandshake(t *testing.T) {
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := server.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		raw := make([]byte, 4096)
		n, err := conn.Read(raw)
		if err != nil {
			done <- err
			return
		}
		text := string(raw[:n])
		header := ""
		for _, line := range strings.Split(text, "\r\n") {
			if strings.HasPrefix(strings.ToLower(line), "sec-websocket-key:") {
				header = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			}
		}
		if header == "" {
			done <- fmt.Errorf("no key")
			return
		}
		// Use a known invalid Accept key: dial must refuse it.
		_, _ = fmt.Fprint(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: invalid\r\n\r\n")
		done <- nil
	}()
	rawURL := "ws://" + server.Addr().String() + "/devtools/page/1"
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = dialCDP(context.Background(), u)
	if err == nil {
		t.Fatal("unverified handshake succeeded")
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestTwitchBrowserLoginFromIsolatedChrome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix test-browser fixture")
	}
	valid := mockValidateServer(t)
	defer valid.Close()
	orig := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = orig }()
	var cdp *httptest.Server
	cdp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `[{"type":"page","url":"https://www.twitch.tv/login","webSocketDebuggerUrl":"ws://127.0.0.1:%s/devtools/page/1"}]`, strings.TrimPrefix(strings.TrimPrefix(cdp.URL, "http://127.0.0.1:"), "http://localhost:"))
		case "/devtools/page/1":
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			key := r.Header.Get("Sec-Websocket-Key")
			hash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(hash[:]))
			if err := buf.Flush(); err != nil {
				t.Error(err)
				return
			}
			kind, request, err := readWebSocketFrame(buf)
			if err != nil || kind != 1 || !bytes.Contains(request, []byte("Network.getCookies")) {
				t.Errorf("bad CDP request: %q / %v", request, err)
				return
			}
			reply := fmt.Sprintf(`{"id":1,"result":{"cookies":[{"name":"auth-token","value":%q,"domain":".twitch.tv"}]}}`, testBrowserToken)
			var header []byte
			if len(reply) < 126 {
				header = []byte{0x81, byte(len(reply))}
			} else {
				header = []byte{0x81, 126, byte(len(reply) >> 8), byte(len(reply))}
			}
			_, _ = conn.Write(append(header, reply...))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdp.Close()
	root := t.TempDir()
	script := filepath.Join(root, "fake-chrome.sh")
	// The browser fixture only writes an ephemeral DevTools port and idles.
	shell := `#!/bin/sh
profile=''
for arg in "$@"; do case "$arg" in --user-data-dir=*) profile="${arg#--user-data-dir=}";; esac; done
printf '%s\n/devtools/browser/1\n' "$TEST_CDP_PORT" > "$profile/DevToolsActivePort"
sleep 15
`
	if err := os.WriteFile(script, []byte(shell), 0700); err != nil {
		t.Fatal(err)
	}
	port := strings.TrimPrefix(strings.TrimPrefix(cdp.URL, "http://127.0.0.1:"), "http://localhost:")
	t.Setenv("JEYVO_BROWSER", script)
	t.Setenv("TEST_CDP_PORT", port)
	a, err := newTwitchAuth(root, valid.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartBrowserLogin(root); err != nil {
		t.Fatalf("start browser: %v", err)
	}
	defer a.CancelLogin()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if a.Status().Connected {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st := a.Status()
	if !st.Connected || st.Login != "viewername" {
		t.Fatalf("browser login not completed: %+v", st)
	}
	if a.token() != testBrowserToken {
		t.Fatal("browser token not saved")
	}
}
