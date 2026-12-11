package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Login happens in a real, separately profiled Chrome/Edge browser. The app
// never gets a password. CDP is only exposed on 127.0.0.1 for the short login
// window, and this code reads only Twitch's auth-token cookie.
func findTwitchBrowser() (string, error) {
	if custom := os.Getenv("JEYVO_BROWSER"); custom != "" {
		if path, err := exec.LookPath(custom); err == nil {
			return path, nil
		}
		return "", errors.New("проверьте путь JEYVO_BROWSER")
	}
	var options []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			options = append(options,
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	case "darwin":
		options = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			filepath.Join(os.Getenv("HOME"), "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
		}
	default:
		options = []string{"google-chrome", "google-chrome-stable", "microsoft-edge", "chromium", "chromium-browser"}
	}
	for _, option := range options {
		if path, err := exec.LookPath(option); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Chrome или Edge не найден. Можно подключить сессию вручную.")
}

func (a *TwitchAuth) StartBrowserLogin(dataDir string, preference ...string) (TwitchSessionStatus, error) {
	wanted := "auto"
	if len(preference) > 0 {
		wanted = preference[0]
	}
	browser, err := findTwitchLoginBrowser(wanted)
	if err != nil {
		return a.Status(), err
	}
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return a.Status(), errors.New("окно входа уже запущено")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	a.cancel = cancel
	a.loginID++
	loginID := a.loginID
	a.browser = "waiting"
	a.loginBrowser = browser.Name
	a.browserError = ""
	a.mu.Unlock()
	// Launch outside the lock. Never use an existing Chrome profile to avoid
	// reading any of the user's unrelated cookies.
	profile, err := os.MkdirTemp(dataDir, "twitch-login-*")
	if err != nil {
		a.failLogin(loginID)
		return a.Status(), err
	}
	var cmd *exec.Cmd
	var geckoPort int
	if browser.Engine == "gecko" {
		// Firefox 141+ uses WebDriver BiDi rather than CDP.
		geckoPort, err = freeLocalPort()
		if err != nil {
			os.RemoveAll(profile)
			a.failLogin(loginID)
			return a.Status(), errors.New("не удалось выделить порт для Firefox")
		}
		cmd = exec.Command(browser.Executable, "-no-remote", "-profile", profile,
			"--remote-debugging-port", strconv.Itoa(geckoPort), "https://www.twitch.tv/login")
	} else {
		cmd = exec.Command(browser.Executable,
			"--user-data-dir="+profile,
			"--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0",
			"--no-first-run", "--no-default-browser-check", "--new-window",
			"https://www.twitch.tv/login")
	}
	// Browser output may contain private profile information. Do not log it.
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		os.RemoveAll(profile)
		a.failLogin(loginID)
		return a.Status(), errors.New("не удалось открыть браузер Twitch")
	}
	go a.monitorBrowserLogin(ctx, cancel, profile, cmd, loginID, browser.Engine, geckoPort)
	return a.Status(), nil
}

func (a *TwitchAuth) failLogin(loginID uint64) {
	a.mu.Lock()
	if loginID != a.loginID {
		a.mu.Unlock()
		return
	}
	cancel := a.cancel
	a.cancel = nil
	a.browser = "error"
	if a.browserError == "" {
		a.browserError = "Браузер закрылся до завершения входа. Повторите попытку."
	}
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *TwitchAuth) monitorBrowserLogin(ctx context.Context, cancel context.CancelFunc, profile string, cmd *exec.Cmd, loginID uint64, engine string, geckoPort int) {
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() {
		cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		_ = os.RemoveAll(profile)
		a.mu.Lock()
		if a.loginID == loginID {
			a.cancel = nil
		}
		a.mu.Unlock()
	}()
	timer := time.NewTicker(2 * time.Second)
	defer timer.Stop()
	var gecko *geckoBiDiClient
	// Avoid validating the same cookie every two seconds while the user is
	// still on the login page. A different cookie is checked immediately.
	var previousToken string
	var previousAttempt time.Time
	defer func() {
		if gecko != nil {
			gecko.close()
		}
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		var token string
		if engine == "gecko" {
			if gecko == nil {
				gecko, _ = openGeckoBiDi(ctx, geckoPort)
			}
			if gecko != nil {
				var fetchErr error
				token, fetchErr = gecko.twitchCookie(ctx)
				if fetchErr != nil {
					gecko.close()
					gecko = nil
				}
			}
		} else {
			token, _ = readChromeTwitchCookie(ctx, profile)
		}
		if token != "" && (token != previousToken || time.Since(previousAttempt) >= 20*time.Second) {
			previousToken, previousAttempt = token, time.Now()
			if _, err := a.importToken(ctx, token, loginID); err == nil {
				return
			} else if ctx.Err() == nil {
				a.mu.Lock()
				if a.loginID == loginID && a.browser == "waiting" {
					// This is safe to display: validate() never embeds the token
					// or Twitch's response body in its errors.
					a.browserError = err.Error()
				}
				a.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			a.mu.Lock()
			if a.loginID == loginID && a.browser == "waiting" {
				if ctx.Err() == context.DeadlineExceeded {
					a.browser, a.browserError = "error", "Время входа истекло. Повторите попытку."
				} else {
					a.browser, a.browserError = "idle", ""
				}
			}
			a.mu.Unlock()
			return
		case <-done:
			a.failLogin(loginID)
			return
		case <-timer.C:
		}
	}
}

// DevToolsActivePort is written by Chrome inside the fresh --user-data-dir.
func readChromeTwitchCookie(ctx context.Context, profile string) (string, error) {
	b, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(b), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || port <= 0 || port > 65535 {
		return "", errors.New("неверный порт браузера")
	}
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/json/list"
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return "", err
	}
	httpClient := &http.Client{Timeout: 1500 * time.Millisecond}
	response, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return "", errors.New("браузер не отвечает")
	}
	var targets []struct {
		Type      string `json:"type"`
		WebSocket string `json:"webSocketDebuggerUrl"`
		URL       string `json:"url"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 128*1024)).Decode(&targets) != nil {
		return "", errors.New("неверный ответ браузера")
	}
	for _, target := range targets {
		if target.Type != "page" || target.WebSocket == "" {
			continue
		}
		// Never attach to unrelated pages. Only the isolated Twitch profile.
		if u, err := url.Parse(target.URL); err != nil || (u.Hostname() != "www.twitch.tv" && u.Hostname() != "twitch.tv") {
			continue
		}
		token, err := twitchCookieViaCDP(ctx, target.WebSocket, port)
		if err == nil && token != "" {
			return token, nil
		}
	}
	return "", nil
}

func twitchCookieViaCDP(ctx context.Context, wsURL string, port int) (string, error) {
	u, err := url.Parse(wsURL)
	if err != nil || u.Scheme != "ws" || u.Host != "127.0.0.1:"+strconv.Itoa(port) && u.Host != "localhost:"+strconv.Itoa(port) {
		return "", errors.New("браузер вернул недопустимый адрес отладки")
	}
	conn, reader, err := dialCDP(ctx, u)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := writeWebSocketFrame(conn, 1, []byte(`{"id":1,"method":"Network.getCookies","params":{"urls":["https://www.twitch.tv/"]}}`)); err != nil {
		return "", err
	}
	_ = conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	for i := 0; i < 32; i++ {
		kind, data, err := readWebSocketFrame(reader)
		if err != nil {
			return "", err
		}
		if kind == 9 {
			_ = writeWebSocketFrame(conn, 10, data)
			continue
		}
		if kind != 1 && kind != 2 {
			continue
		}
		var result struct {
			ID     int `json:"id"`
			Result struct {
				Cookies []struct {
					Name   string `json:"name"`
					Value  string `json:"value"`
					Domain string `json:"domain"`
				} `json:"cookies"`
			} `json:"result"`
		}
		if json.Unmarshal(data, &result) != nil || result.ID != 1 {
			continue
		}
		for _, cookie := range result.Result.Cookies {
			if cookie.Name == "auth-token" && (cookie.Domain == ".twitch.tv" || cookie.Domain == "twitch.tv" || cookie.Domain == "www.twitch.tv") {
				return tokenFromWebCookie(cookie.Value), nil
			}
		}
		return "", nil
	}
	return "", errors.New("браузер не прислал данные сессии")
}

func dialCDP(ctx context.Context, u *url.URL) (net.Conn, *bufio.Reader, error) {
	d := net.Dialer{Timeout: 1300 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (net.Conn, *bufio.Reader, error) { conn.Close(); return nil, nil, err }
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return fail(err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	resource := u.EscapedPath()
	if resource == "" {
		resource = "/"
	}
	if u.RawQuery != "" {
		resource += "?" + u.RawQuery
	}
	// No Origin header: this is a native local CDP client, not a web page.
	_, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", resource, u.Host, key)
	if err != nil {
		return fail(err)
	}
	br := bufio.NewReader(conn)
	response, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		return fail(err)
	}
	_ = response.Body.Close() // upgrade body is empty; net.Conn remains open
	if response.StatusCode != http.StatusSwitchingProtocols {
		return fail(errors.New("браузер отказал в подключении"))
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if response.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		return fail(errors.New("неверный ответ WebSocket"))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, br, nil
}

// RFC 6455: client frames MUST be masked. Payloads are limited to 1 MiB.
func writeWebSocketFrame(w io.Writer, opcode byte, payload []byte) error {
	if len(payload) > 1<<20 {
		return errors.New("WebSocket payload too long")
	}
	header := []byte{0x80 | opcode}
	switch {
	case len(payload) < 126:
		header = append(header, 0x80|byte(len(payload)))
	case len(payload) <= 65535:
		header = append(header, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		header = append(header, 0x80|127, 0, 0, 0, 0, byte(len(payload)>>24), byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload)))
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header = append(header, mask...)
	masked := make([]byte, len(payload))
	for i, v := range payload {
		masked[i] = v ^ mask[i%4]
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readWebSocketFrame(r io.Reader) (byte, []byte, error) {
	var b [2]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, nil, err
	}
	if b[0]&0x80 == 0 {
		return 0, nil, errors.New("фрагментированный кадр WebSocket")
	}
	opcode := b[0] & 15
	length := uint64(b[1] & 0x7f)
	switch length {
	case 126:
		var n [2]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(n[:]))
	case 127:
		var n [8]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(n[:])
	}
	if length > 1<<20 {
		return 0, nil, errors.New("слишком большой ответ WebSocket")
	}
	var mask [4]byte
	masked := b[1]&0x80 != 0
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	data := make([]byte, int(length))
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range data {
			data[i] ^= mask[i%4]
		}
	}
	return opcode, data, nil
}
