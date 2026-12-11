package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChannelAvatarPersistsLastGoodImageAcrossRestart(t *testing.T) {
	image := tinyAvatarPNG(t)
	var calls int
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Hostname() {
		case "gql.twitch.tv":
			return eventSubTestResponse(r, 200, `{"data":{"user":{"login":"stintik","profileImageURL":"https://static-cdn.jtvnw.net/jtv_user_pictures/stintik.png"}}}`), nil
		case "static-cdn.jtvnw.net":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("avatar CDN received an OAuth token")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(image)), Header: http.Header{}, ContentLength: int64(len(image)), Request: r}, nil
		}
		t.Errorf("Unexpected host %s", r.URL.Host)
		return eventSubTestResponse(r, 404, ""), nil
	})}
	folder := filepath.Join(t.TempDir(), "avatars")
	first := newChannelAvatarCache(client, nil)
	first.cacheDir = folder
	initial := first.get(context.Background(), "stintik")
	if initial.contentType != "image/png" || !bytes.Equal(initial.data, image) {
		t.Fatal("no avatar")
	}
	if calls != 2 {
		t.Fatalf("network calls=%d", calls)
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".img") {
		t.Fatalf("invalid cache path: %v %v", entries, err)
	}
	// The second instance intentionally cannot reach Twitch or its CDN.
	offline := newChannelAvatarCache(&http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected network call to %s", r.URL)
		return eventSubTestResponse(r, 503, ""), nil
	})}, nil)
	offline.cacheDir = folder
	cached := offline.get(context.Background(), "stintik")
	if cached.contentType != "image/png" || !bytes.Equal(cached.data, image) {
		t.Fatal("last-good avatar lost after restart")
	}
	// Corrupted entries cannot be returned as HTML or script through the avatar endpoint.
	if err := os.WriteFile(offline.storedAvatarPath("kick:bad"), []byte("<html>bad</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := offline.readStoredAvatar("kick:bad"); ok {
		t.Fatal("untrusted cache content accepted")
	}
}

// When OAuth was restored but not yet validated, old credentials must not
// block anonymous avatar lookup behind a slow 401/refresh cycle.
func TestChannelAvatarBypassesUnvalidatedRestoredOAuth(t *testing.T) {
	image := tinyAvatarPNG(t)
	var helixRequests int
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "api.twitch.tv":
			helixRequests++
			return eventSubTestResponse(r, 401, ""), nil
		case "gql.twitch.tv":
			return eventSubTestResponse(r, 200, `{"data":{"user":{"login":"stintik","profileImageURL":"https://static-cdn.jtvnw.net/jtv_user_pictures/s.png"}}}`), nil
		case "static-cdn.jtvnw.net":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(image)), Header: http.Header{}, ContentLength: int64(len(image)), Request: r}, nil
		}
		t.Errorf("unexpected host %s", r.URL.Host)
		return eventSubTestResponse(r, 404, ""), nil
	})}
	es := &eventSubService{client: client, creds: eventSubToken{Access: "expired", ClientID: testEventSubClientID}, status: EventSubStatus{Connected: true, AuthState: "restored"}}
	avatar := newChannelAvatarCache(client, es).get(context.Background(), "stintik")
	if avatar.contentType != "image/png" || !bytes.Equal(avatar.data, image) || helixRequests != 0 {
		t.Fatalf("avatar fallback blocked: mime=%s helix=%d", avatar.contentType, helixRequests)
	}
}
