package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestChannelHubGroupsAndBulk(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "state")
	store, err := newStore(folder)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.createChannelGroup("Команда", "")
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.createChannelGroup("Новости", parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.createChannelGroup("новости", parent.ID); err == nil {
		t.Fatal("duplicate sibling name")
	}
	if _, err := store.updateChannelGroup(parent.ID, "Команда", child.ID); err == nil {
		t.Fatal("cycle must fail")
	}
	if _, err := store.createChannelGroup("Новости", ""); err != nil {
		t.Fatal("same name under different parent", err)
	}
	if err := store.addChannel(Channel{ID: "a", Name: "Channel A", URL: "https://twitch.tv/first", Quality: "best", Enabled: true, GroupID: child.ID}); err != nil {
		t.Fatal(err)
	}
	if err := store.addChannel(Channel{ID: "b", Name: "Channel B", URL: "https://twitch.tv/second", Quality: "best", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := store.addChannel(Channel{ID: "c", Name: "Channel C", URL: "https://twitch.tv/third", Quality: "best", GroupID: "not-real"}); err == nil {
		t.Fatal("invalid group accepted")
	}
	if _, err := store.patchChannel("a", map[string]json.RawMessage{"group_id": json.RawMessage(`"not-real"`)}); err == nil {
		t.Fatal("invalid patch accepted")
	}
	if _, err := store.bulkChannels([]string{"a", "b", "missing"}, "disable", ""); err == nil {
		t.Fatal("non-atomic bulk")
	}
	if !store.read().Channels[0].Enabled {
		t.Fatal("partial edit after rejected bulk")
	}
	if _, err := store.bulkChannels([]string{"a", "a"}, "move", parent.ID); err == nil {
		t.Fatal("duplicate ids")
	}
	if _, err := store.bulkChannels([]string{"a", "b"}, "move", "unknown"); err == nil {
		t.Fatal("invalid target")
	}
	if _, err := store.bulkChannels([]string{"a", "b"}, "move", parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.bulkChannels([]string{"a", "b"}, "disable", ""); err != nil {
		t.Fatal(err)
	}
	for _, ch := range store.read().Channels {
		if ch.Enabled || ch.GroupID != parent.ID {
			t.Fatalf("bulk result: %+v", ch)
		}
	}
	if err := store.deleteChannelGroup(parent.ID); err == nil {
		t.Fatal("deleted occupied folder")
	}
	if err := store.deleteChannelGroup(child.ID); err != nil {
		t.Fatal("empty child not deleted", err)
	}
	if _, err := store.bulkChannels([]string{"a", "b"}, "move", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.deleteChannelGroup(parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.bulkChannels([]string{}, "enable", ""); err == nil {
		t.Fatal("empty list")
	}
	if _, err := store.bulkChannels([]string{"a"}, "wrong", ""); err == nil {
		t.Fatal("unknown action")
	}
	if _, err := store.bulkChannels([]string{"a", "b"}, "enable", ""); err != nil {
		t.Fatal(err)
	}
	for _, ch := range store.read().Channels {
		if !ch.Enabled {
			t.Fatal("enable failed")
		}
	}
	reloaded, err := newStore(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.read().Channels) != 2 || len(reloaded.read().Groups) != 1 {
		t.Fatal("groups/channels not persisted")
	}
}

func TestChannelHubViewsAndDeletion(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g, err := store.createChannelGroup("Обзоры", "")
	if err != nil {
		t.Fatal(err)
	}
	view := ChannelView{Name: "Только эфир", Query: "тест", GroupID: g.ID, State: "recording", Platform: "twitch", Enabled: "enabled", Sort: "priority"}
	saved, err := store.createChannelView(view)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" {
		t.Fatal("no id")
	}
	if err := store.deleteChannelGroup(g.ID); err == nil {
		t.Fatal("deleted group referenced by saved filter")
	}
	if _, err := store.createChannelView(view); err == nil {
		t.Fatal("duplicate view")
	}
	view.Name = "Вывод"
	view.Platform = "javascript"
	if _, err := store.createChannelView(view); err == nil {
		t.Fatal("invalid filter")
	}
	view.Platform = "twitch"
	view.GroupID = "orphan"
	if _, err := store.createChannelView(view); err == nil {
		t.Fatal("nonexistent group in saved view")
	}
	if err := store.deleteChannelView(saved.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.deleteChannelGroup(g.ID); err != nil {
		t.Fatal(err)
	}
}

func TestChannelHubHTTPAndOrigins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	folder := t.TempDir()
	store, err := newStore(folder)
	if err != nil {
		t.Fatal(err)
	}
	manager := newManager(ctx, store, http.DefaultClient)
	defer func() { cancel(); manager.wait() }()
	srv := httptest.NewServer(newHandler(store, manager, http.DefaultClient, webui.Static()))
	defer srv.Close()
	request := func(method, path, body string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method != "GET" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, data
	}
	code, data := request("POST", "/api/channel-groups", `{"name":"Игры","parent_id":""}`)
	if code != 201 {
		t.Fatalf("create group %d %s", code, data)
	}
	var created struct {
		Group ChannelGroup `json:"group"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	id := created.Group.ID
	if code, _ := request("POST", "/api/channel-groups", `{"name":"bad","untrusted":1}`); code != 400 {
		t.Fatal("unknown field accepted")
	}
	if code, _ := request("PATCH", "/api/channel-groups/"+id, `{"name":"Лучшие","parent_id":""}`); code != 200 {
		t.Fatal("rename group")
	}
	if code, _ := request("POST", "/api/channels", `{"name":"Test","url":"https://twitch.tv/test","group_id":"`+id+`","enabled":false}`); code != 201 {
		t.Fatal("create grouped channel")
	}
	code, data = request("GET", "/api/state", "")
	if code != 200 {
		t.Fatal(code)
	}
	var state struct {
		Channels []Channel      `json:"channels"`
		Groups   []ChannelGroup `json:"channel_groups"`
		Views    []ChannelView  `json:"channel_views"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Channels) != 1 || state.Channels[0].GroupID != id || len(state.Groups) != 1 || len(state.Views) != 0 {
		t.Fatalf("API state: %s", data)
	}
	cid := state.Channels[0].ID
	if code, _ := request("POST", "/api/channels/bulk", `{"action":"enable","ids":["`+cid+`","absent"]}`); code != 400 {
		t.Fatal("bulk missing id accepted")
	}
	if store.read().Channels[0].Enabled {
		t.Fatal("partial HTTP bulk")
	}
	if code, _ := request("POST", "/api/channels/bulk", `{"action":"enable","ids":["`+cid+`"]}`); code != 200 {
		t.Fatal("bulk enable")
	}
	if !store.read().Channels[0].Enabled {
		t.Fatal("HTTP bulk edit not persisted")
	}
	if code, _ := request("POST", "/api/channel-views", `{"name":"Смотрю","query":"","group_id":"`+id+`","state":"recording","platform":"all","enabled":"all","sort":"name"}`); code != 201 {
		t.Fatal("create saved view")
	}
	code, data = request("GET", "/api/state", "")
	if code != 200 || !strings.Contains(string(data), `"Смотрю"`) {
		t.Fatalf("saved view missing: %s", data)
	}
	// Unknown origin must fail before any user-data mutation.
	req, _ := http.NewRequest("POST", srv.URL+"/api/channels/bulk", strings.NewReader(`{"action":"disable","ids":["`+cid+`"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 || !store.read().Channels[0].Enabled {
		t.Fatal("Origin bypass")
	}
	reloaded, err := newStore(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.read().Views) != 1 || len(reloaded.read().Groups) != 1 {
		t.Fatal("not persisted")
	}
}
