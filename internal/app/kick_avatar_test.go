package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestKickAvatarUsesTrustedCDNAndCaches(t *testing.T) {
	pngImage := tinyAvatarPNG(t)
	var profileCalls, imageCalls atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "kick.com":
			profileCalls.Add(1)
			if r.URL.Path != "/api/v2/channels/b0aty" {
				t.Errorf("unexpected Kick route: %s", r.URL)
			}
			return eventSubTestResponse(r, 200, `{"user":{"profilepic":"https://d2egosedh0nm8l.cloudfront.net/images/user/42/profile_image/photo.webp"}}`), nil
		case "d2egosedh0nm8l.cloudfront.net":
			imageCalls.Add(1)
			if r.Header.Get("Authorization") != "" {
				t.Error("avatar CDN must not receive auth")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(pngImage)), Header: http.Header{}, ContentLength: int64(len(pngImage)), Request: r}, nil
		default:
			t.Errorf("untrusted hostname contacted: %s", r.URL.Hostname())
			return eventSubTestResponse(r, 404, ``), nil
		}
	})}
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.addChannel(Channel{ID: "kick1", Name: "b0aty", URL: "https://kick.com/b0aty", Quality: "best", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), store, client)
	srv := httptest.NewServer(newHandler(store, manager, client, webui.Static()))
	defer srv.Close()
	for i := 0; i < 2; i++ {
		resp, err := http.Get(srv.URL + "/api/channels/kick1/avatar")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(raw, pngImage) {
			t.Fatalf("unexpected Kick avatar: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	if profileCalls.Load() != 1 || imageCalls.Load() != 1 {
		t.Fatalf("cache failed: profile=%d image=%d", profileCalls.Load(), imageCalls.Load())
	}
}

func TestKickAvatarRejectsUntrustedImageURL(t *testing.T) {
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "kick.com" {
			t.Errorf("SSRF attempt to %s", r.URL.Hostname())
		}
		return eventSubTestResponse(r, 200, `{"user":{"profilepic":"https://127.0.0.1/images/user/avatar.png"}}`), nil
	})}
	avatar := newChannelAvatarCache(client, nil).getPlatform(context.Background(), "kick", "b0aty")
	if !strings.Contains(avatar.contentType, "svg") {
		t.Fatalf("expected safe fallback: %s", avatar.contentType)
	}
	for _, urlString := range []string{"http://files.kick.com/images/a.png", "https://files.kick.com.evil.example/images/a.png", "https://files.kick.com@evil.com/images/a.png", "https://127.0.0.1/images/a.png", "https://d2egosedh0nm8l.cloudfront.net/secret.png"} {
		u, err := url.Parse(urlString)
		if err != nil {
			t.Fatal(err)
		}
		if allowedAvatarURL("kick", u) {
			t.Errorf("untrusted URL accepted %s", urlString)
		}
	}
}
func TestSingleMP4RepairEncoderWhitelist(t *testing.T) {
	for _, encoder := range []string{"copy", "libx264", "h264_nvenc", "h264_videotoolbox"} {
		if !singleMP4RepairEncoder(encoder) {
			t.Errorf("expected supported encoder: %s", encoder)
		}
	}
	for _, encoder := range []string{"hevc_nvenc", "hevc_videotoolbox", "evil", ""} {
		if singleMP4RepairEncoder(encoder) {
			t.Errorf("unexpected encoder: %s", encoder)
		}
	}
}
