package app

import (
	"bufio"
	"context"
	"encoding/base64"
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
	"strconv"
	"strings"
	"time"
)

// Twitch's current first-party client-integrity script, also referenced by
// Streamlink's Twitch plugin (Oct 2026). This URL and its behavior are not a
// public API; do not silently substitute a fake token when Twitch changes it.
const twitchIntegrityScript = "https://k.twitchcdn.net/149e9513-01fa-4fb0-aad4-566afd725d1b/2d206a39-8ed7-437e-a3be-862e0f06eea3/p.js"

// Let Twitch calculate its token in Chromium. The browser's Twitch document is
// replaced with minimal HTML using CDP Fetch.fulfillRequest, so unrelated page
// scripts are not allowed to see the account's OAuth cookie/token.
// Chromium is needed ONLY when renewing Client-Integrity; the Go HLS recorder
// keeps running without it. No password/cookie is copied into Chrome's profile.
func acquireClientIntegrityInBrowser(ctx context.Context, root, channel, sessionToken string) (twitchIntegrityCredential, error) {
	var empty twitchIntegrityCredential
	browser, err := findTwitchBrowser()
	if err != nil {
		return empty, errors.New("не найден Chrome, Edge или Chromium")
	}
	profile, err := os.MkdirTemp(root, "twitch-ci-*")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(profile)
	args := []string{"--user-data-dir=" + profile, "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", "--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-default-apps"}
	// Set JEYVO_INTEGRITY_VISIBLE=1 if a site requires a visible browser.
	// Headless is the default so background recorders need no desktop session.
	if os.Getenv("JEYVO_INTEGRITY_VISIBLE") != "1" {
		args = append(args, "--headless=new", "--window-size=1180,800")
	}
	args = append(args, "about:blank")
	cmd := exec.CommandContext(ctx, browser, args...)
	if os.Getenv("JEYVO_INTEGRITY_VISIBLE") != "1" {
		hideCommandWindow(cmd)
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return empty, errors.New("не удалось запустить Chromium")
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	port, wsURL, err := waitForChromePage(ctx, profile)
	if err != nil {
		return empty, err
	}
	u, err := url.Parse(wsURL)
	if err != nil || u.Scheme != "ws" || (u.Host != "127.0.0.1:"+strconv.Itoa(port) && u.Host != "localhost:"+strconv.Itoa(port)) {
		return empty, errors.New("Chrome вернул недопустимый адрес отладки")
	}
	conn, reader, err := dialCDP(ctx, u)
	if err != nil {
		return empty, errors.New("не удалось подключиться к Chrome DevTools")
	}
	defer conn.Close()
	targetURL := "https://www.twitch.tv/" + channel
	dev := &integrityCDP{conn: conn, reader: reader, targetURL: targetURL, deadline: time.Now().Add(25 * time.Second)}
	if err = dev.call("Page.enable", map[string]any{}, nil); err != nil {
		return empty, err
	}
	if err = dev.call("Runtime.enable", map[string]any{}, nil); err != nil {
		return empty, err
	}
	if err = dev.call("Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"}}}, nil); err != nil {
		return empty, err
	}
	if err = dev.call("Page.navigate", map[string]any{"url": targetURL}, nil); err != nil {
		return empty, err
	}
	// Page.navigate can return before Chrome has made/paused the request.
	// Do not evaluate the integrity script inside the old about:blank tab.
	if err = dev.waitForDocument(); err != nil {
		return empty, err
	}

	deviceID := secureRandom(16) // exactly 32 lowercase hexadecimal chars
	// Avoid interpolation of untrusted values as JS source. Only JSON-string
	// literals produced by Go's encoder are embedded in the expression.
	headers := map[string]string{"Client-ID": twitchClientID}
	if sessionToken != "" {
		headers["Authorization"] = "OAuth " + sessionToken
	}
	expr := twitchIntegrityExpression(headers, deviceID)
	var result struct {
		Result struct {
			Result struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"result"`
			ExceptionDetails json.RawMessage `json:"exceptionDetails"`
		} `json:"result"`
	}
	if err = dev.call("Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true, "userGesture": false}, &result); err != nil {
		return empty, err
	}
	if len(result.Result.ExceptionDetails) > 0 || result.Result.Result.Type != "string" {
		return empty, errors.New("Twitch не выдал Client-Integrity в браузере")
	}
	var payload struct {
		Token      string `json:"token"`
		Expiration int64  `json:"expiration"`
	}
	if json.Unmarshal([]byte(result.Result.Result.Value), &payload) != nil || !validIntegrityText(payload.Token) {
		return empty, errors.New("Twitch вернул неверный Client-Integrity")
	}
	// Twitch's expiration is milliseconds since Unix epoch, not a TTL.
	if payload.Expiration < 1_000_000_000_000 {
		return empty, errors.New("неверный срок действия Client-Integrity")
	}
	expiration := time.UnixMilli(payload.Expiration)
	if time.Until(expiration) <= time.Minute || time.Until(expiration) > 30*24*time.Hour {
		return empty, errors.New("Client-Integrity уже истёк или содержит неверную дату")
	}
	return twitchIntegrityCredential{Token: payload.Token, DeviceID: deviceID, ExpiresAt: expiration}, nil
}

func waitForChromePage(ctx context.Context, profile string) (int, string, error) {
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	httpClient := &http.Client{Timeout: 1200 * time.Millisecond}
	for {
		content, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		if err == nil {
			first := strings.TrimSpace(strings.SplitN(string(content), "\n", 2)[0])
			p, e := strconv.Atoi(first)
			if e == nil && p > 0 && p <= 65535 {
				endpoint := "http://127.0.0.1:" + strconv.Itoa(p) + "/json/list"
				req, _ := http.NewRequestWithContext(wait, "GET", endpoint, nil)
				resp, e := httpClient.Do(req)
				if e == nil {
					var pages []struct {
						Type      string `json:"type"`
						URL       string `json:"url"`
						WebSocket string `json:"webSocketDebuggerUrl"`
					}
					if resp.StatusCode == 200 {
						_ = json.NewDecoder(io.LimitReader(resp.Body, 128*1024)).Decode(&pages)
					}
					resp.Body.Close()
					for _, page := range pages {
						if page.Type == "page" && page.WebSocket != "" && (page.URL == "about:blank" || strings.HasPrefix(page.URL, "https://www.twitch.tv/")) {
							return p, page.WebSocket, nil
						}
					}
				}
			}
		}
		select {
		case <-wait.Done():
			return 0, "", errors.New("Chromium не запустил локальную отладку")
		case <-ticker.C:
		}
	}
}

// The HTML document used during acquisition is deliberately empty and has a
// Twitch origin; the only external JS it executes is Twitch's own integrity
// implementation. The script's Promise is evaluated entirely in Chromium.
func twitchIntegrityExpression(headers map[string]string, deviceID string) string {
	encodedHeaders, _ := json.Marshal(headers)
	encodedDevice, _ := json.Marshal(deviceID)
	encodedScript, _ := json.Marshal(twitchIntegrityScript)
	return fmt.Sprintf(`new Promise((resolve,reject) => {
 const timer=setTimeout(()=>reject(new Error('integrity timeout')),20000);
 const done=(p)=>p.then(x=>{clearTimeout(timer);resolve(x)},e=>{clearTimeout(timer);reject(e)});
 function configure(){ window.KPSDK.configure([{protocol:'https:',method:'POST',domain:'gql.twitch.tv',path:'/integrity'}]); }
 async function fetchToken(){
   const headers=Object.assign(%s,{'x-device-id':%s});
   const r=await window.fetch('https://gql.twitch.tv/integrity',{
      headers,body:null,method:'POST',mode:'cors',credentials:'omit'
   });
   if(r.status!==200) throw new Error('integrity HTTP error');
   return JSON.stringify(await r.json());
 }
 const start=()=>{
   document.addEventListener('kpsdk-load',configure,{once:true});
   document.addEventListener('kpsdk-ready',()=>done(fetchToken()),{once:true});
   const script=document.createElement('script');
   script.addEventListener('error',()=>reject(new Error('integrity script failed')),{once:true});
   script.src=%s; document.body.appendChild(script);
 };
 const ready=()=>{ if(document.body) start(); else setTimeout(ready,40); };
 ready();
})`, string(encodedHeaders), string(encodedDevice), string(encodedScript))
}

type integrityCDP struct {
	conn       net.Conn
	reader     *bufio.Reader
	nextID     int
	targetURL  string
	deadline   time.Time
	fulfilled  bool
	pageLoaded bool
}

func (d *integrityCDP) send(method string, params any) (int, error) {
	d.nextID++
	data, err := json.Marshal(map[string]any{"id": d.nextID, "method": method, "params": params})
	if err != nil {
		return 0, err
	}
	if err = writeWebSocketFrame(d.conn, 1, data); err != nil {
		return 0, err
	}
	return d.nextID, nil
}

func (d *integrityCDP) call(method string, params any, result any) error {
	id, err := d.send(method, params)
	if err != nil {
		return err
	}
	_ = d.conn.SetReadDeadline(d.deadline)
	for {
		op, payload, err := readWebSocketFrame(d.reader)
		if err != nil {
			return errors.New("Chromium не ответил на запрос Client-Integrity")
		}
		if op == 9 {
			_ = writeWebSocketFrame(d.conn, 10, payload)
			continue
		}
		if op == 8 {
			return errors.New("Chromium закрыл соединение")
		}
		if op != 1 && op != 2 {
			continue
		}
		var message struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Error  json.RawMessage `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(payload, &message) != nil {
			continue
		}
		if message.Method == "Fetch.requestPaused" {
			if err = d.fulfillOrContinue(message.Params); err != nil {
				return err
			}
			continue
		}
		if message.Method == "Page.loadEventFired" && d.fulfilled {
			d.pageLoaded = true
		}
		if message.ID != id {
			continue
		}
		if len(message.Error) > 0 {
			return errors.New("Chromium отклонил команду " + method)
		}
		if method == "Page.navigate" {
			var navigation struct {
				ErrorText string `json:"errorText"`
			}
			_ = json.Unmarshal(message.Result, &navigation)
			if navigation.ErrorText != "" {
				return errors.New("Chromium не смог открыть адрес Twitch: сеть или политика браузера заблокировала переход")
			}
		}
		if result != nil {
			// Callers get the native CDP result object, wrapped as needed.
			serialized, _ := json.Marshal(map[string]json.RawMessage{"result": message.Result})
			if err = json.Unmarshal(serialized, result); err != nil {
				return err
			}
		}
		return nil
	}
}

func (d *integrityCDP) fulfillOrContinue(raw json.RawMessage) error {
	var paused struct {
		RequestID string `json:"requestId"`
		Request   struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &paused) != nil || paused.RequestID == "" {
		return errors.New("неверное событие Chrome Fetch")
	}
	if !d.fulfilled && paused.Request.URL == d.targetURL {
		d.fulfilled = true
		_, err := d.send("Fetch.fulfillRequest", map[string]any{
			"requestId":       paused.RequestID,
			"responseCode":    200,
			"responseHeaders": []map[string]string{{"name": "Content-Type", "value": "text/html; charset=utf-8"}, {"name": "Cache-Control", "value": "no-store"}},
			"body":            base64.StdEncoding.EncodeToString([]byte("<!doctype html><html><head><title>Twitch Integrity</title></head><body></body></html>")),
		})
		return err
	}
	_, err := d.send("Fetch.continueRequest", map[string]any{"requestId": paused.RequestID})
	return err
}

// Wait until the intercepted Twitch document actually commits and loads.
// Chrome replies to Page.navigate before delivering its Fetch.requestPaused
// event on some versions; evaluating JS earlier would use about:blank.
func (d *integrityCDP) waitForDocument() error {
	_ = d.conn.SetReadDeadline(d.deadline)
	for !d.fulfilled || !d.pageLoaded {
		opcode, data, err := readWebSocketFrame(d.reader)
		if err != nil {
			return errors.New("Chromium не загрузил страницу Client-Integrity")
		}
		if opcode == 9 {
			_ = writeWebSocketFrame(d.conn, 10, data)
			continue
		}
		if opcode == 8 {
			return errors.New("Chromium закрыл страницу")
		}
		if opcode != 1 && opcode != 2 {
			continue
		}
		var message struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		if message.Method == "Fetch.requestPaused" {
			if err = d.fulfillOrContinue(message.Params); err != nil {
				return err
			}
		} else if message.Method == "Page.loadEventFired" && d.fulfilled {
			d.pageLoaded = true
		}
	}
	return nil
}
