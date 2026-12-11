package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func tinyAvatarPNG(t *testing.T) []byte {
	t.Helper()
	pic := image.NewRGBA(image.Rect(0, 0, 2, 2))
	pic.Set(0, 0, color.RGBA{R: 245, G: 92, B: 125, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestChannelAvatarFetchCachesOfficialImageAndProtectsSession(t *testing.T) {
	img := tinyAvatarPNG(t)
	var usersCalls, imageCalls atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.twitch.tv":
			usersCalls.Add(1)
			if r.URL.Path != "/helix/users" || r.URL.Query().Get("login") != "stintik" || r.Header.Get("Authorization") != "Bearer access" || r.Header.Get("Client-Id") != testEventSubClientID {
				t.Errorf("wrong authenticated profile lookup: %s %s", r.URL, r.Header)
			}
			return eventSubTestResponse(r, 200, `{"data":[{"login":"stintik","profile_image_url":"https://static-cdn.jtvnw.net/jtv_user_pictures/stintik-profile_image-300x300.png"}]}`), nil
		case "static-cdn.jtvnw.net":
			imageCalls.Add(1)
			if r.Header.Get("Authorization") != "" {
				t.Error("OAuth token leaked to image CDN")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(img)), Header: http.Header{}, ContentLength: int64(len(img)), Request: r}, nil
		default:
			t.Errorf("unexpected external host %s", r.URL.Host)
			return eventSubTestResponse(r, 404, ""), nil
		}
	})}
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = st.addChannel(Channel{ID: "test", Name: "Макс", URL: "https://www.twitch.tv/stintik", Quality: "best", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), st, client)
	manager.eventsub = &eventSubService{client: client, creds: eventSubToken{Access: "access", ClientID: testEventSubClientID}}
	server := httptest.NewServer(newHandler(st, manager, client, webui.Static()))
	defer server.Close()
	for i := 0; i < 3; i++ {
		resp, e := http.Get(server.URL + "/api/channels/test/avatar")
		if e != nil {
			t.Fatal(e)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(body, img) {
			t.Fatalf("avatar status=%d content=%s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if !strings.Contains(resp.Header.Get("Cache-Control"), "max-age=") {
			t.Fatal("missing image cache header")
		}
	}
	if usersCalls.Load() != 1 || imageCalls.Load() != 1 {
		t.Fatalf("cache miss: users=%d cdn=%d", usersCalls.Load(), imageCalls.Load())
	}
	req, _ := http.NewRequest("GET", server.URL+"/api/channels/test/avatar", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross origin status %d", resp.StatusCode)
	}
	resp, e = http.Get(server.URL + "/api/channels/not-a-channel/avatar")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown channel %d", resp.StatusCode)
	}
}

func TestChannelAvatarRejectsUntrustedCDNAndHandlesMissingOAuth(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		// The anonymous Twitch public GQL endpoint may be used without EventSub.
		if r.URL.Host == "gql.twitch.tv" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Client-Id") != twitchClientID {
				t.Error("anonymous GQL request has wrong auth headers")
			}
			return eventSubTestResponse(r, 200, `{"data":{"user":{"login":"stintik","profileImageURL":"https://static-cdn.jtvnw.net.attacker.test/jtv_user_pictures/a.png"}}}`), nil
		}
		t.Errorf("untrusted avatar redirected request to %s", r.URL)
		return eventSubTestResponse(r, 404, ""), nil
	})}
	es := &eventSubService{client: client}
	avatarCache := newChannelAvatarCache(client, es)
	missing := avatarCache.get(context.Background(), "stintik")
	if !bytes.Equal(missing.data, defaultAvatar) || calls.Load() != 1 {
		t.Fatal("missing OAuth should attempt anonymous public profile once but reject untrusted URLs")
	}
	// Negative responses are short-lived, rather than retrying on each redraw.
	again := avatarCache.get(context.Background(), "stintik")
	if !again.until.After(time.Now()) || calls.Load() != 1 {
		t.Fatal("missing negative cache")
	}
}

func TestChannelAvatarAnonymousGQLUsesTwitchImageWithoutEventSub(t *testing.T) {
	img := tinyAvatarPNG(t)
	var gqlCalls, imageCalls atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "gql.twitch.tv":
			gqlCalls.Add(1)
			if r.Method != http.MethodPost || r.Header.Get("Client-Id") != twitchClientID || r.Header.Get("Authorization") != "" {
				t.Error("invalid anonymous Twitch GraphQL request")
			}
			var request struct {
				Variables struct {
					Login string `json:"login"`
				} `json:"variables"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Variables.Login != "stintik" {
				t.Error("wrong GQL login")
			}
			return eventSubTestResponse(r, 200, `{"data":{"user":{"login":"stintik","profileImageURL":"https://static-cdn.jtvnw.net/jtv_user_pictures/avatar-300.png"}}}`), nil
		case "static-cdn.jtvnw.net":
			imageCalls.Add(1)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(img)), Header: http.Header{}, ContentLength: int64(len(img)), Request: r}, nil
		default:
			t.Errorf("unexpected host %s", r.URL.Host)
			return eventSubTestResponse(r, 404, ""), nil
		}
	})}
	cache := newChannelAvatarCache(client, nil)
	for i := 0; i < 3; i++ {
		result := cache.get(context.Background(), "stintik")
		if result.contentType != "image/png" || !bytes.Equal(result.data, img) {
			t.Fatalf("not an official cached Twitch avatar: %+v", result)
		}
	}
	if gqlCalls.Load() != 1 || imageCalls.Load() != 1 {
		t.Fatalf("not cached: gql=%d image=%d", gqlCalls.Load(), imageCalls.Load())
	}
	// If Twitch temporarily rejects an image after the TTL expires, preserve
	// the last known good version rather than painting a blank avatar.
	cache.mu.Lock()
	val := cache.values["stintik"]
	val.until = time.Now().Add(-time.Second)
	cache.values["stintik"] = val
	cache.mu.Unlock()
	client.Transport = deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		return eventSubTestResponse(r, 503, ""), nil
	})
	result := cache.get(context.Background(), "stintik")
	if result.contentType != "image/png" || !bytes.Equal(result.data, img) {
		t.Fatal("lost last known good avatar during Twitch downtime")
	}
}

func TestChannelAvatarUsesConnectedBrowserSessionHelix(t *testing.T) {
	img := tinyAvatarPNG(t)
	var helix, cdn, gql atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.twitch.tv":
			helix.Add(1)
			if r.Header.Get("Authorization") != "Bearer browser-session-token" || r.Header.Get("Client-Id") != twitchClientID || r.URL.Query().Get("login") != "stintik" {
				t.Error("browser session Helix credentials mismatch")
			}
			return eventSubTestResponse(r, 200, `{"data":[{"login":"stintik","profile_image_url":"https://static-cdn.jtvnw.net/jtv_user_pictures/verified.png"}]}`), nil
		case "static-cdn.jtvnw.net":
			cdn.Add(1)
			if r.Header.Get("Authorization") != "" || r.Header.Get("Client-Id") != "" {
				t.Error("leaked browser token to CDN")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(img)), Header: http.Header{}, ContentLength: int64(len(img)), Request: r}, nil
		case "gql.twitch.tv":
			gql.Add(1)
			return eventSubTestResponse(r, 500, ""), nil
		default:
			t.Errorf("unexpected host %s", r.URL.Host)
			return eventSubTestResponse(r, 404, ""), nil
		}
	})}
	cache := newChannelAvatarCache(client, nil)
	cache.auth = &TwitchAuth{creds: twitchCredential{Token: "browser-session-token"}}
	result := cache.get(context.Background(), "stintik")
	if result.contentType != "image/png" || !bytes.Equal(result.data, img) || helix.Load() != 1 || cdn.Load() != 1 || gql.Load() != 0 {
		t.Fatal("not loaded with connected browser session")
	}
}
