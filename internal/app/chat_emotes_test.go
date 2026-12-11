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
	"sync"
	"testing"

	"github.com/0xDive/jeyvo/internal/chatemotes"
)

const sevenTVULID = "01FENYTR8G0002F9SXMYCSXCYH"

func TestStreamerNicknameEmoteLookupWithoutFFZ(t *testing.T) {
	requests := make(map[string]int)
	var requestsMu sync.Mutex
	client := &http.Client{Transport: requestTransport(func(r *http.Request) (*http.Response, error) {
		path := r.URL.Host + r.URL.Path
		requestsMu.Lock()
		requests[path]++
		requestsMu.Unlock()
		status := 200
		data := "{}"
		switch path {
		case "api.frankerfacez.com/v1/room/stintik":
			status = 404
		case "api.frankerfacez.com/v1/set/global":
			data = `{"default_sets":[],"sets":{}}`
		case "api.betterttv.net/3/cached/emotes/global":
			data = `[]`
		case "api.betterttv.net/3/cached/users/twitch/987654":
			data = `{"channelEmotes":[{"id":"0123456789abcdef01234567","code":"BTTVwave"}],"sharedEmotes":[]}`
		case "api.7tv.app/v3/emote-sets/global":
			data = `{"emotes":[]}`
		case "api.7tv.app/v3/users/twitch/987654":
			data = `{"emote_set":{"emotes":[{"id":"` + sevenTVULID + `","name":"Wave777"}]}}`
		case "gql.twitch.tv/gql":
			status = 403 // The GQL lookup is often unavailable.
		case "api.ivr.fi/v2/twitch/user/stintik":
			data = `{"id":"987654","login":"stintik"}`
		default:
			t.Errorf("unexpected provider URL: %v", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header)}, nil
	})}
	cat := chatemotes.NewService(client, twitchGQL, twitchClientID).Catalog(context.Background(), "Stintik")
	if !cat.IDResolved || cat.TwitchLogin != "stintik" {
		t.Fatalf("nickname not resolved: %+v", cat)
	}
	if cat.ChannelStatus["7tv"] != "loaded" || cat.ChannelCounts["7tv"] != 1 || cat.ChannelStatus["bttv"] != "loaded" || cat.ChannelCounts["bttv"] != 1 {
		t.Fatalf("wrong channel emotes: %+v", cat)
	}
	if cat.ChannelStatus["ffz"] != "none" {
		t.Fatalf("FFZ room absence was not detected: %+v", cat)
	}
	if !chatemotes.ValidEmote("7tv", sevenTVULID) || chatemotes.ValidEmote("bttv", sevenTVULID) {
		t.Fatal("incorrect 7TV ULID validation")
	}
	if _, ok := chatemotes.ImageURL("7tv", sevenTVULID); !ok {
		t.Fatal("new 7TV IDs cannot be proxied")
	}
	found := false
	for _, em := range cat.Emotes {
		if em.Code == "Wave777" && em.Provider == "7tv" && em.ID == sevenTVULID && em.Scope == "channel" {
			found = true
		}
	}
	if !found {
		t.Fatalf("channel emote was dropped: %+v", cat.Emotes)
	}
	requestsMu.Lock()
	ivrLookups := requests["api.ivr.fi/v2/twitch/user/stintik"]
	requestsMu.Unlock()
	if ivrLookups != 1 {
		t.Fatalf("nickname lookup missing: got %d IVR requests", ivrLookups)
	}
	// A cached lookup must not send more requests when users seek in the video.
	before := len(cat.Emotes)
	if got := chatemotes.NewService(client, twitchGQL, twitchClientID); got == nil {
		t.Fatal("service creation failed")
	}
	if len(cat.Emotes) != before {
		t.Fatal("cache mutated")
	}
}

func TestSevenTVAlternateIDFormats(t *testing.T) {
	var emotes []ChatEmote
	raw := `{"emote_set":{"emotes":[{"id":"` + sevenTVULID + `","data":{"name":"NewStyle"}},{"id":"7123456789abcdef01234567","name":"Legacy"},{"id":"../../danger","name":"Bad"}]}}`
	if err := chatemotes.ParseSevenTV([]byte(raw), "channel", &emotes); err != nil {
		t.Fatal(err)
	}
	if len(emotes) != 2 || emotes[0].Code != "NewStyle" || emotes[1].Code != "Legacy" {
		t.Fatalf("incorrect 7TV decoding: %+v", emotes)
	}
	if err := chatemotes.ParseSevenTV([]byte(`{"errors":true}`), "channel", &emotes); err == nil {
		t.Fatal("accepted upstream error as empty emote set")
	}
}

func TestEmoteArchiveSnapshotAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	rec := Record{ID: "rec", Platform: "twitch", TwitchLogin: "stintik", OutputStem: filepath.Join(dir, "stream")}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	cat := ChatEmoteCatalog{TwitchLogin: "stintik", Emotes: []ChatEmote{{Code: "ArchivedWave", ID: sevenTVULID, Provider: "7tv", Scope: "channel"}}, GlobalCounts: map[string]int{}, ChannelCounts: map[string]int{}, ChannelStatus: map[string]string{}, Providers: map[string]bool{}}
	if err := saveChatEmoteSnapshot(rec, cat); err != nil {
		t.Fatal(err)
	}
	s, err := loadChatEmoteSnapshot(rec)
	if err != nil || len(s.Emotes) != 1 || s.TwitchLogin != "stintik" {
		t.Fatalf("snapshot not saved: %+v %v", s, err)
	}
	current := ChatEmoteCatalog{Emotes: []ChatEmote{{Code: "ArchivedWave", ID: "1123456789abcdef01234567", Provider: "bttv", Scope: "channel"}}, Providers: map[string]bool{}, GlobalCounts: map[string]int{}, ChannelCounts: map[string]int{}, ChannelStatus: map[string]string{"7tv": "unavailable"}}
	merged := withRecordEmoteSnapshot(current, s)
	if !merged.Snapshot || len(merged.Emotes) != 1 || merged.Emotes[0].ID != sevenTVULID || merged.ChannelStatus["7tv"] != "snapshot" || merged.ChannelCounts["7tv"] != 1 {
		t.Fatalf("archived emote was not preferred: %+v", merged)
	}
	if len(recordSidecars(rec)) < 2 {
		t.Fatal("snapshot missing from media backup sidecars")
	}
	// A streamer can remove an emote during a long broadcast. Refreshing its
	// snapshot must preserve the older code for already recorded chat.
	fresh := ChatEmoteCatalog{TwitchLogin: "stintik", Emotes: []ChatEmote{{Code: "LaterWave", ID: "7123456789abcdef01234567", Provider: "7tv", Scope: "channel"}}}
	if err := saveChatEmoteSnapshot(rec, fresh); err != nil {
		t.Fatal(err)
	}
	persisted, err := loadChatEmoteSnapshot(rec)
	if err != nil || len(persisted.Emotes) != 2 {
		t.Fatalf("refresh dropped old emotes: %+v %v", persisted, err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte(`{"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := chatEmoteSnapshotPath(rec)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err == nil {
		if _, err := loadChatEmoteSnapshot(rec); err == nil {
			t.Fatal("followed malicious emote snapshot symlink")
		}
	}
}

func TestEmoteRecordUsesSavedStreamerLogin(t *testing.T) {
	st, _, _, root := deleteFixture(t)
	rec := Record{ID: "archive-4271", Platform: "Twitch", Name: "Макс", TwitchLogin: "stintik", OutputStem: filepath.Join(root, "archive"), Status: "done"}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	cat := ChatEmoteCatalog{TwitchLogin: "stintik", Emotes: []ChatEmote{{Code: "ArchivedWave", ID: sevenTVULID, Provider: "7tv", Scope: "channel"}}}
	if err := saveChatEmoteSnapshot(rec, cat); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: requestTransport(func(r *http.Request) (*http.Response, error) {
		// No providers are needed to display the saved snapshot after losing
		// the configured channel and Twitch OAuth.
		return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	a := &API{store: st, emotes: chatemotes.NewService(client, twitchGQL, twitchClientID)}
	req := httptest.NewRequest(http.MethodGet, "/api/recordings/archive-4271/emotes", nil)
	w := httptest.NewRecorder()
	a.handleChatEmoteCatalog(w, req)
	if w.Code != 200 {
		t.Fatalf("API rejected saved channel emotes: %d %s", w.Code, w.Body.String())
	}
	var out ChatEmoteCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Snapshot || out.TwitchLogin != "stintik" || out.ChannelStatus["7tv"] != "snapshot" || len(out.Emotes) != 1 {
		t.Fatalf("archived login lost: %+v", out)
	}
}
