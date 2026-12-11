package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/0xDive/jeyvo/internal/chatbadges"
)

func TestBadgeCatalogLastGoodCacheAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache")
	upstream := &http.Client{Transport: badgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "badges.twitch.tv" {
			return badgeResponse(200, "application/json", []byte(`{"badge_sets":{"moderator":{"versions":{"1":{"image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2","title":"Mod"}}}}}`)), nil
		}
		return badgeResponse(404, "application/json", nil), nil
	})}
	first := chatbadges.NewService(upstream, path, nil)
	a := first.Catalog(context.Background(), "someone", "")
	if len(a.Badges) != 1 {
		t.Fatalf("did not cache official badge: %#v", a)
	}
	offline := chatbadges.NewService(&http.Client{Transport: badgeRoundTrip(func(*http.Request) (*http.Response, error) {
		return badgeResponse(503, "text/plain", nil), nil
	})}, path, nil)
	b := offline.Catalog(context.Background(), "someone", "")
	if len(b.Badges) != 1 || b.Badges[0].ImageID != a.Badges[0].ImageID || b.Note == "" {
		t.Fatalf("lost last-good badge artwork: %#v", b)
	}
}

func TestBadgeImageCacheSurvivesOffline(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Minimal valid GIF, only public artwork bytes are cached.
	image := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\xff\xff\xff\x00\x00\x00!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	calls := 0
	client := &http.Client{Transport: badgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return badgeResponse(200, "image/gif", image), nil
	})}
	a := &API{store: st, client: client}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		a.serveChatBadgeImage(rec, httptest.NewRequest(http.MethodGet, "/api/badges/"+exampleBadge, nil))
		if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), image) {
			t.Fatalf("bad cached response %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("badge re-fetched despite disk cache: %d", calls)
	}
	offline := &API{store: st, client: &http.Client{Transport: badgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected CDN request after restart: %s", r.URL)
		return badgeResponse(503, "text/plain", nil), nil
	})}}
	rec := httptest.NewRecorder()
	offline.serveChatBadgeImage(rec, httptest.NewRequest(http.MethodGet, "/api/badges/"+exampleBadge, nil))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), image) {
		t.Fatalf("offline badge not available: %d", rec.Code)
	}
}
