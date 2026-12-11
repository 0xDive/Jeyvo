package chatemotes

import (
	"net/http"
	"testing"
	"time"
)

func TestEmoteCacheManualRefreshLimited(t *testing.T) {
	cache := NewService(&http.Client{}, "https://gql.twitch.tv/gql", "test-client")
	if !cache.Refresh("stintik") || cache.Refresh("stintik") {
		t.Fatal("manual refresh is not rate limited")
	}
	cache.mu.Lock()
	cache.manual["stintik"] = time.Now().Add(-21 * time.Second)
	cache.mu.Unlock()
	if !cache.Refresh("stintik") {
		t.Fatal("manual refresh did not recover")
	}
}
