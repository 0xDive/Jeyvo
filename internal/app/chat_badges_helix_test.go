package app

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xDive/jeyvo/internal/chatbadges"
)

func TestHelixOfficialBadgesAndChannelOverride(t *testing.T) {
	clientID := testEventSubClientID
	access := "valid-access"
	var calls atomic.Int32
	client := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Host != "api.twitch.tv" {
			t.Errorf("badges must use official Helix first: %s", req.URL.String())
			return badgeResponse(502, "text/plain", nil), nil
		}
		if req.Header.Get("Authorization") != "Bearer "+access || req.Header.Get("Client-Id") != clientID {
			t.Error("missing authorized Twitch headers")
		}
		if req.URL.Path == "/helix/chat/badges/global" {
			return badgeResponse(200, "application/json", []byte(`{"data":[{"set_id":"vip","versions":[{"id":"1","title":"Global VIP","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"}]},{"set_id":"evil","versions":[{"id":"1","image_url_2x":"https://evil.example/image"}]}]}`)), nil
		}
		if req.URL.Path == "/helix/chat/badges" && req.URL.Query().Get("broadcaster_id") == "12345" {
			return badgeResponse(200, "application/json", []byte(`{"data":[{"set_id":"vip","versions":[{"id":"1","title":"Channel VIP","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"}]}]}`)), nil
		}
		t.Errorf("unexpected Twitch request: %s", req.URL)
		return badgeResponse(404, "text/plain", nil), nil
	})}
	es := &eventSubService{client: client, creds: eventSubToken{ClientID: clientID, Access: access}}
	service := chatbadges.NewService(client, "", es.badgeHelixData)
	catalog := service.Catalog(context.Background(), "channel", "12345")
	if len(catalog.Badges) != 1 || catalog.Badges[0].Title != "Channel VIP" || catalog.Badges[0].Scope != "channel" || calls.Load() != 2 {
		t.Fatalf("expected channel artwork from official Helix; got %+v, calls %d", catalog, calls.Load())
	}
}

func TestHelixReauthorizationDoesNotSendRevokedToken(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Host == "api.twitch.tv" {
			t.Errorf("revoked token was sent to Helix")
		}
		return badgeResponse(503, "text/plain", nil), nil
	})}
	service := chatbadges.NewService(client, "", (&eventSubService{client: client, creds: eventSubToken{ClientID: testEventSubClientID, Access: "revoked", ReauthorizationRequired: true}}).badgeHelixData)
	result := service.Catalog(context.Background(), "channel", "")
	if calls.Load() != 1 || len(result.Badges) != 0 || !strings.Contains(result.Note, "Twitch") {
		t.Fatalf("expected safe public fallback and error note; got %+v calls=%d", result, calls.Load())
	}
}

func TestHelixParserNeverAcceptsNonTwitchArtwork(t *testing.T) {
	data := []byte(`{"data":[{"set_id":"moderator","versions":[{"id":"1","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"},{"id":"2","image_url_2x":"https://example.com/evil"}]}]}`)
	badges, err := chatbadges.ParseHelixSets(data, "global")
	if err != nil || len(badges) != 1 || badges[0].Name != "moderator" {
		t.Fatalf("bad Helix parsing %+v %v", badges, err)
	}
	if _, err = chatbadges.ParseHelixSets([]byte(`{"error":"unsupported"}`), "global"); err == nil {
		t.Fatal("invalid Helix error parsed as empty success")
	}
}

func TestBadgeHistoricalCatalogRetainsVerifiedRetiredVersions(t *testing.T) {
	path := t.TempDir()
	firstClient := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		return badgeResponse(200, "application/json", []byte(`{"badge_sets":{"glitchcon2020":{"versions":{"1":{"title":"2020 event","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"}}}}}`)), nil
	})}
	first := chatbadges.NewService(firstClient, path, nil)
	if got := first.Catalog(context.Background(), "channel", ""); len(got.Badges) != 1 {
		t.Fatalf("first catalog %+v", got)
	}
	freshClient := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		return badgeResponse(200, "application/json", []byte(`{"badge_sets":{"moderator":{"versions":{"1":{"title":"Moderator","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"}}}}}`)), nil
	})}
	fresh := chatbadges.NewService(freshClient, path, nil)
	got := fresh.Catalog(context.Background(), "channel", "")
	if len(got.Badges) != 2 {
		t.Fatalf("a retired Twitch event badge was discarded: %+v", got)
	}
}
