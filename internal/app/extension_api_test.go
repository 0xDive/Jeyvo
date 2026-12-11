package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestExtensionCannotReadSessionAndPairIsOneUse(t *testing.T) {
	const token = "abcdefghijklmnopqrstuvwxyz123456"
	validation := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "OAuth "+token {
			http.Error(w, "rejected", 401)
			return
		}
		fmt.Fprintf(w, `{"client_id":%q,"login":"testviewer","user_id":"12","expires_in":0}`, twitchClientID)
	}))
	defer validation.Close()
	old := twitchValidateEndpoint
	twitchValidateEndpoint = validation.URL
	defer func() { twitchValidateEndpoint = old }()
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, store, http.DefaultClient)
	m.auth, err = newTwitchAuth(dir, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(newHandler(store, m, http.DefaultClient, webui.Static()))
	defer server.Close()
	post := func(url, origin, payload string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest("POST", server.URL+url, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(raw)
	}
	resp, body := post("/api/twitch/extension/pair", "", `{}`)
	if resp.StatusCode != 200 {
		t.Fatalf("pair %d %s", resp.StatusCode, body)
	}
	var pair struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(body), &pair); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"code":%q,"token":%q}`, pair.Code, token)
	resp, body = post("/api/twitch/extension/complete", "https://outside.test", payload)
	if resp.StatusCode != 403 {
		t.Fatalf("web origin bypassed: %d", resp.StatusCode)
	}
	resp, body = post("/api/twitch/extension/complete", "moz-extension://extensionid", payload)
	if resp.StatusCode != 200 || !strings.Contains(body, "testviewer") {
		t.Fatalf("extension auth %d %s", resp.StatusCode, body)
	}
	resp, _ = post("/api/twitch/extension/complete", "moz-extension://extensionid", payload)
	if resp.StatusCode != 403 {
		t.Fatal("replayed one-use pairing code")
	}
	state, err := http.Get(server.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(state.Body)
	state.Body.Close()
	if strings.Contains(string(raw), token) {
		t.Fatal("browser session leaked through state API")
	}
}
