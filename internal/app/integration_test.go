package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestManagerAndTelegramLifecycle(t *testing.T) {
	firstSegment, err := os.ReadFile("testdata/continuous_455_00.ts")
	if err != nil {
		t.Fatal(err)
	}
	secondSegment, err := os.ReadFile("testdata/continuous_455_01.ts")
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	hls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			w.Header().Set("Content-Type", "video/mp2t")
			if strings.HasSuffix(r.URL.Path, "/100.ts") {
				_, _ = w.Write(firstSegment)
			} else {
				_, _ = w.Write(secondSegment)
			}
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			index := hits.Add(1)
			manifest := "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:100\n#EXT-X-TARGETDURATION:1\n#EXTINF:2,\n/100.ts\n"
			if index >= 2 {
				manifest += "#EXTINF:2,\n/101.ts\n"
			}
			if index >= 3 {
				manifest += "#EXT-X-ENDLIST\n"
			}
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, manifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer hls.Close()
	received := make(chan string, 4)
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		received <- fmt.Sprint(obj["text"])
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer tg.Close()
	before := telegramAPI
	telegramAPI = tg.URL
	defer func() { telegramAPI = before }()
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.patchSettings(map[string]json.RawMessage{
		"telegram_token":   json.RawMessage(`"test_secret"`),
		"telegram_chat_id": json.RawMessage(`"123"`),
		"recordings_dir":   json.RawMessage(`"` + filepath.ToSlash(t.TempDir()) + `"`),
		"poll_interval":    json.RawMessage(`5`),
	}); err != nil {
		t.Fatal(err)
	}
	ch := Channel{ID: newID(), Name: "test", URL: hls.URL + "/live.m3u8", Enabled: true, Quality: "best"}
	if err = store.addChannel(ch); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, store, &http.Client{Timeout: 10 * time.Second})
	stop := sync.OnceFunc(func() { cancel(); m.wait() })
	defer stop()
	m.startBackgroundWorkers()
	m.sync()
	var record Record
	deadline := time.After(30 * time.Second)
waitDone:
	for {
		select {
		case <-deadline:
			t.Fatal("no completed recording")
		default:
		}
		d := store.read()
		if len(d.Recordings) > 0 && d.Recordings[0].Status == "done" {
			record = d.Recordings[0]
			break waitDone
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	if record.DurationSeconds != 4 || record.Bytes < 30000 || len(record.Files) != 1 || !strings.HasSuffix(record.Files[0].Path, ".mp4") {
		t.Fatalf("recording %+v", record)
	}
	if strings.Contains(record.Files[0].Path, ".part") {
		t.Fatalf("unfinished name %+v", record.Files)
	}
	saved, err := os.ReadFile(record.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte("moov")) || !bytes.Contains(saved, []byte("avcC")) {
		t.Fatal("MP4 file has no video metadata")
	}
	if _, err := os.Stat(strings.TrimSuffix(record.Files[0].Path, ".mp4") + ".ts"); !os.IsNotExist(err) {
		t.Fatal("temporary TS was not removed after successful remux")
	}
	var messages [2]string
	for i := range messages {
		select {
		case messages[i] = <-received:
		case <-time.After(3 * time.Second):
			t.Fatalf("received %d of 2 Telegram notifications after shutdown", i)
		}
	}
	first, second := messages[0], messages[1]
	if !strings.Contains(first, "Началась запись") || (!strings.Contains(second, "4.0") && !strings.Contains(second, "00:00:04")) || !strings.Contains(second, ".mp4") {
		t.Fatalf("Telegram order/messages: %s -- %s", first, second)
	}
	if strings.Contains(first, "test_secret") || strings.Contains(second, "test_secret") {
		t.Fatal("telegram token leaked")
	}
}

func TestAPIAndTokenProtection(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, store, &http.Client{Timeout: 2 * time.Second})
	defer func() { cancel(); m.wait() }()
	f, err := webui.Static(), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(newHandler(store, m, m.client, f))
	defer server.Close()
	base := server.URL
	client := server.Client()
	apiCall := func(method, path, body string) (int, string) {
		t.Helper()
		var payload io.Reader
		if body != "" {
			payload = strings.NewReader(body)
		}
		req, e := http.NewRequest(method, base+path, payload)
		if e != nil {
			t.Fatal(e)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, string(out)
	}
	code, body := apiCall("GET", "/api/health", "")
	if code != 200 || !strings.Contains(body, `"status":"ok"`) {
		t.Fatalf("health: %d %s", code, body)
	}
	code, body = apiCall("POST", "/api/channels", `{"name":"Demo","url":"https://example.org/live.m3u8","enabled":false}`)
	if code != 201 {
		t.Fatalf("add: %d %s", code, body)
	}
	code, body = apiCall("PATCH", "/api/settings", `{"telegram_token":"test_secret","telegram_chat_id":"123"}`)
	if code != 200 {
		t.Fatalf("settings: %d %s", code, body)
	}
	code, body = apiCall("GET", "/api/state", "")
	if code != 200 || strings.Contains(body, "test_secret") || !strings.Contains(body, `"telegram_token_saved":true`) {
		t.Fatalf("leak or bad state: %d %s", code, body)
	}
	code, _ = apiCall("GET", "/app.js", "")
	if code != 200 {
		t.Fatal("embedded frontend missing")
	}
	// Cross-site requests should be blocked even for harmless endpoints.
	req, _ := http.NewRequest("POST", base+"/api/channels", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.invalid")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin request allowed: %d", resp.StatusCode)
	}
}

func TestKickAndTwitchResolvers(t *testing.T) {
	var mu sync.Mutex
	called := []string{}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		called = append(called, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/kick/live" {
			fmt.Fprint(w, `{"playback_url":"https://media.example/v.m3u8","livestream":{"session_title":"Запуск игры","id":123},"user":{"username":"streamer"}}`)
			return
		}
		if r.URL.Path == "/kick/off" {
			fmt.Fprint(w, `{"playback_url":"","livestream":null}`)
			return
		}
		if r.URL.Path == "/gql" {
			if r.Header.Get("Client-Id") == "" {
				t.Error("client id missing")
			}
			fmt.Fprint(w, `{"data":{"streamPlaybackAccessToken":{"value":"token","signature":"sig"}}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer mock.Close()
	oldKick, oldTwitch := kickAPI, twitchGQL
	kickAPI = mock.URL + "/kick/"
	twitchGQL = mock.URL + "/gql"
	defer func() { kickAPI = oldKick; twitchGQL = oldTwitch }()
	info, err := kickResolve(context.Background(), mock.Client(), "https://kick.com/live")
	if err != nil || info.Title != "Запуск игры" || info.Author != "streamer" {
		t.Fatalf("kick %+v %v", info, err)
	}
	info, err = kickResolve(context.Background(), mock.Client(), "https://kick.com/off")
	if err != nil || info.Live {
		t.Fatalf("kick offline %+v %v", info, err)
	}
	info, err = twitchResolve(context.Background(), mock.Client(), "https://www.twitch.tv/streamer")
	if err != nil || !info.Live || !strings.Contains(info.PlaylistURL, "token=token") {
		t.Fatalf("twitch %+v %v", info, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(called) != 3 {
		t.Fatalf("no 3 API requests: %v", called)
	}
}
