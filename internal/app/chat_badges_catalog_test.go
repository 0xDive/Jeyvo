package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/chatbadges"
)

const exampleBadge = "e33d2521-c8ec-4e1a-a326-6f5c00fea0e0"

type badgeRoundTrip func(*http.Request) (*http.Response, error)

func (fn badgeRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func badgeResponse(status int, contentType string, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}
func TestBadgeURLMustBeOfficialTwitchCDN(t *testing.T) {
	ok := "https://static-cdn.jtvnw.net/badges/v1/" + exampleBadge + "/2"
	if got := chatbadges.ParseBadgeID(ok); got != exampleBadge {
		t.Fatalf("valid badge id: %q", got)
	}
	for _, invalid := range []string{
		"http://static-cdn.jtvnw.net/badges/v1/" + exampleBadge + "/2",
		"https://evil.test/badges/v1/" + exampleBadge + "/2",
		"https://static-cdn.jtvnw.net.evil.test/badges/v1/" + exampleBadge + "/2",
		"https://static-cdn.jtvnw.net/badges/v1/" + exampleBadge + "/2?q=1",
		"https://static-cdn.jtvnw.net/badges/v1/..%2Ffoo/2",
		"https://static-cdn.jtvnw.net/badges/v1/not-a-uuid/2",
	} {
		if chatbadges.ParseBadgeID(invalid) != "" {
			t.Errorf("accepted badge URL %s", invalid)
		}
	}
}
func TestTwitchBadgeCatalogAndChannelOverride(t *testing.T) {
	transport := badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "badges.twitch.tv":
			if strings.Contains(req.URL.Path, "/channels/") {
				return badgeResponse(200, "application/json", []byte(`{"badge_sets":{"vip":{"versions":{"1":{"image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2","title":"Channel VIP"}}}}}`)), nil
			}
			return badgeResponse(200, "application/json", []byte(`{"badge_sets":{"vip":{"versions":{"1":{"image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2","title":"Global VIP"}}},"evil":{"versions":{"1":{"image_url_2x":"https://evil.test/icon.png"}}}}}`)), nil
		}
		return badgeResponse(404, "text/plain", []byte("missing")), nil
	})
	service := chatbadges.NewService(&http.Client{Transport: transport}, "", nil)
	catalog := service.Catalog(context.Background(), "channel", "12345")
	if len(catalog.Badges) != 1 || catalog.Badges[0].Title != "Channel VIP" || catalog.Badges[0].Scope != "channel" {
		t.Fatalf("bad badge catalog: %+v", catalog)
	}
}
func TestTwitchBadgeAssetProxyRejectsInvalidMedia(t *testing.T) {
	client := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "static-cdn.jtvnw.net" {
			t.Errorf("wrong badge host: %s", req.URL.Host)
		}
		return badgeResponse(200, "image/svg+xml", []byte("<svg></svg>")), nil
	})}
	a := &API{client: client}
	for _, value := range []string{"javascript:alert(1)", "bad.png", exampleBadge} {
		rec := httptest.NewRecorder()
		a.serveChatBadgeImage(rec, httptest.NewRequest(http.MethodGet, "/api/badges/"+value, nil))
		if rec.Code == 200 {
			t.Fatalf("unsafe badge was served: %s", value)
		}
	}
}
