package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/chatemotes"
	"github.com/0xDive/jeyvo/internal/twitchchat"
)

func TestPlayerChatIndexAndSeek(t *testing.T) {
	dir := t.TempDir()
	rec := Record{ID: "record42", OutputStem: filepath.Join(dir, "video"), DurationSeconds: 400}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	lines := []string{
		`{"user":"First","text":"hello","at_seconds":1}`,
		`bad-json`,
		`{"user":"Second","text":"Pog","at_seconds":65}`,
		`{"user":"Third","text":"test","at_seconds":85}`,
		`{"user":"Fourth","text":"later","at_seconds":301}`,
	}
	if err := os.WriteFile(rec.ChatFile, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := recordChatSummary(rec)
	if err != nil || !summary.Available || summary.TotalMessages != 4 || summary.FirstMessageSeconds != 1 || summary.LastMessageSeconds != 301 || summary.BucketSeconds != 60 || summary.PeakMessages != 2 || summary.PeakAtSeconds != 60 {
		t.Fatalf("bad summary %+v %v", summary, err)
	}
	page, err := recordChatWindow(rec, 80)
	if err != nil || len(page.Messages) != 3 || page.Messages[0].User != "First" || page.Messages[1].User != "Second" || page.Messages[2].User != "Third" {
		t.Fatalf("bad window %+v %v", page, err)
	}
	page, err = recordChatWindow(rec, 0)
	if err != nil || len(page.Messages) != 3 {
		t.Fatalf("bad first window %+v %v", page, err)
	}
	page, err = recordChatWindow(rec, 290)
	if err != nil || len(page.Messages) != 4 || page.Messages[2].User != "Third" || page.Messages[3].User != "Fourth" {
		t.Fatalf("bad later window %+v %v", page, err)
	}
	if _, err = recordChatWindow(rec, -1); err == nil {
		t.Fatal("accepted invalid timestamp")
	}
	if _, err = recordChatWindow(rec, 8*24*3600); err == nil {
		t.Fatal("accepted excessive timestamp")
	}
	// The sparse index must notice an appended chat without requiring restart.
	f, err := os.OpenFile(rec.ChatFile, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte(`{"user":"Late","text":"appended","at_seconds":330}` + "\n"))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	summary, err = recordChatSummary(rec)
	if err != nil || summary.TotalMessages != 5 {
		t.Fatalf("index stale: %+v %v", summary, err)
	}
	// Prevent a renamed symlink from exposing another chat file.
	outside := filepath.Join(t.TempDir(), "sensitive")
	_ = os.WriteFile(outside, []byte(`{"user":"secret","at_seconds":2}`+"\n"), 0600)
	if err := os.Remove(rec.ChatFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, rec.ChatFile); err == nil {
		if _, err := recordChatSummary(rec); err == nil {
			t.Fatal("followed malicious symlink")
		}
	}
}
func TestPlayerNativeTwitchEmoteTags(t *testing.T) {
	msg, ok := twitchchat.ParsePrivmsg("@display-name=Someone;id=abc;emotes=25:0-4 :someone!a@a PRIVMSG #test :Kappa Hi", "test")
	if !ok || len(msg.TwitchEmotes) != 1 || msg.TwitchEmotes[0].Code != "Kappa" || msg.TwitchEmotes[0].ID != "25" {
		t.Fatalf("emotes lost: %+v %t", msg, ok)
	}
	if got := twitchchat.ParseEmoteTag("25:120-145/1:-1-4", "hi"); len(got) != 0 {
		t.Fatalf("accepted invalid indices: %+v", got)
	}
	if got := twitchchat.ParseEmoteTag("25:0-4", "😀Kappa"); len(got) != 1 || got[0].Code != "😀Kap" { // Twitch uses UTF16, invalid length should not panic
		// Our parser keeps the literal slice: it must remain finite and safe.
		if len(got) > 1 {
			t.Fatalf("unexpected many %+v", got)
		}
	}
}
func TestPlayerEmoteProvidersAndImageSecurity(t *testing.T) {
	var emotes []ChatEmote
	if err := chatemotes.ParseSevenTV([]byte(`{"emotes":[{"id":"0123456789abcdef01234567","name":"AYAYA"}]}`), "global", &emotes); err != nil {
		t.Fatal(err)
	}
	if err := chatemotes.ParseBTTV([]byte(`[{"id":"1123456789abcdef01234567","code":"Pog"}]`), "global", &emotes); err != nil {
		t.Fatal(err)
	}
	if err := chatemotes.ParseFFZGlobal([]byte(`{"default_sets":[5],"sets":{"5":{"emoticons":[{"id":123,"name":"CatBag"}]},"900":{"emoticons":[{"id":456,"name":"private"}]}}}`), &emotes); err != nil {
		t.Fatal(err)
	}
	if len(emotes) != 3 {
		t.Fatalf("unexpected emotes %+v", emotes)
	}
	if emotes[0].Provider != "7tv" || emotes[1].Provider != "bttv" || emotes[2].Provider != "ffz" {
		t.Fatalf("wrong provider %+v", emotes)
	}
	for _, tc := range []struct{ provider, id string }{{"7tv", "../passwd"}, {"bttv", "deadbeef"}, {"ffz", "123/../hello"}, {"twitch", "www.attacker.tld"}, {"evil", "0123456789abcdef01234567"}} {
		if _, ok := chatemotes.ImageURL(tc.provider, tc.id); ok {
			t.Fatalf("accepted unsafe image: %+v", tc)
		}
	}
	// The proxy always fetches one fixed CDN hostname and refuses redirects.
	client := &http.Client{Transport: requestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "cdn.betterttv.net" {
			t.Errorf("bad CDN host %s", r.URL.Host)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("<script>bad</script>")), Header: http.Header{}, ContentLength: 20}, nil
	})}
	api := &API{client: client}
	req := httptest.NewRequest("GET", "/api/emotes/bttv/0123456789abcdef01234567", nil)
	w := httptest.NewRecorder()
	api.serveChatEmoteImage(w, req)
	if w.Code != 404 {
		t.Fatalf("proxy returned active content: %d", w.Code)
	}
}

type requestTransport func(*http.Request) (*http.Response, error)

func (fn requestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func TestPlayerEmoteCatalogGlobalAndChannel(t *testing.T) {
	client := &http.Client{Transport: requestTransport(func(r *http.Request) (*http.Response, error) {
		body := "{}"
		switch r.URL.Host + r.URL.Path {
		case "api.frankerfacez.com/v1/room/mychannel":
			body = `{"room":{"twitch_id":1234},"sets":{"4":{"emoticons":[{"id":25,"name":"Wave"}]}}}`
		case "api.frankerfacez.com/v1/set/global":
			body = `{"default_sets":[1],"sets":{"1":{"emoticons":[{"id":30,"name":"Hey"}]}}}`
		case "api.betterttv.net/3/cached/emotes/global":
			body = `[{"id":"0123456789abcdef01234567","code":"Pog"}]`
		case "api.betterttv.net/3/cached/users/twitch/1234":
			body = `{"channelEmotes":[{"id":"1123456789abcdef01234567","code":"Pog"}]}`
		case "api.7tv.app/v3/emote-sets/global":
			body = `{"emotes":[{"id":"2123456789abcdef01234567","name":"AYAYA"}]}`
		case "api.7tv.app/v3/users/twitch/1234":
			body = `{"emote_set":{"emotes":[{"id":"3123456789abcdef01234567","name":"WOAH"}]}}`
		default:
			t.Errorf("unexpected URL: %s", r.URL.String())
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}
	catalog := chatemotes.NewService(client, twitchGQL, twitchClientID).Catalog(context.Background(), "mychannel")
	if len(catalog.Emotes) != 6 {
		t.Fatalf("catalog incomplete %+v", catalog)
	}
	if len(catalog.Providers) != 3 {
		t.Fatalf("catalog providers %+v", catalog.Providers)
	}
	for _, em := range catalog.Emotes {
		if em.Code == "Pog" && em.Scope == "channel" {
			return
		}
	}
	t.Fatal("channel emote missing")
}
func TestPlayerReplayJSONShape(t *testing.T) {
	summary := ChatReplaySummary{Available: false, Activity: []ChatActivityPoint{}}
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"activity":[]`) {
		t.Fatalf("nil array instead of []: %s", raw)
	}
}

func TestPlayerChatReplayAPI(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "player-replay", "done", "example.mp4")
	rec := st.read().Recordings[0]
	rec.OutputStem = filepath.Join(root, "channel", "2026-10-19", "example")
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	if err := os.MkdirAll(filepath.Dir(rec.ChatFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rec.ChatFile, []byte(`{"user":"A","text":"Pog","at_seconds":2}`+"\n"+`{"user":"B","text":"AYAYA","at_seconds":12}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, map[string]any) { return requestLibrary44(t, srv.URL, "GET", path, "") }
	status, body := get("/api/recordings/player-replay/chat/summary")
	if status != 200 || body["available"] != true || body["total_messages"] != float64(2) {
		t.Fatalf("bad chat summary %d %+v", status, body)
	}
	status, body = get("/api/recordings/player-replay/chat?author=a")
	if status != 200 || len(body["messages"].([]any)) != 1 || body["messages"].([]any)[0].(map[string]any)["user"] != "A" {
		t.Fatalf("author filter included mentions: %d %+v", status, body)
	}
	status, body = get("/api/recordings/player-replay/chat/window?at=12")
	if status != 200 || len(body["messages"].([]any)) != 2 {
		t.Fatalf("bad window %d %+v", status, body)
	}
	status, _ = get("/api/recordings/player-replay/chat/window?at=NaN")
	if status != 400 {
		t.Fatalf("invalid seek accepted %d", status)
	}
	status, _ = get("/api/recordings/player-replay/chat/window?at=-3")
	if status != 400 {
		t.Fatalf("negative seek accepted %d", status)
	}
	status, _ = get("/api/recordings/not-a-record/chat/summary")
	if status != 404 {
		t.Fatalf("other records leaked: %d", status)
	}
}
