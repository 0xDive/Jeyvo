package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Twitch can accept a first-party browser token with HTTP 200 and
// expires_in=0. That is not equivalent to an explicit 401 Unauthorized.
func TestTwitchZeroExpiryCanRecordAndSurviveRestart(t *testing.T) {
	var revoked atomic.Bool
	var playbackRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/validate":
			if revoked.Load() || r.Header.Get("Authorization") != "OAuth "+testBrowserToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprintf(w, `{"client_id":%q,"login":"viewername","user_id":"789","expires_in":0}`, twitchClientID)
		case "/gql":
			if r.Header.Get("Authorization") != "OAuth "+testBrowserToken {
				t.Errorf("playback attempted without browser auth-token: %q", r.Header.Get("Authorization"))
			}
			playbackRequests.Add(1)
			_, _ = w.Write([]byte(`{"data":{"streamPlaybackAccessToken":{"value":"abc","signature":"def"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oldValidate, oldGQL := twitchValidateEndpoint, twitchGQL
	twitchValidateEndpoint, twitchGQL = server.URL+"/validate", server.URL+"/gql"
	defer func() { twitchValidateEndpoint, twitchGQL = oldValidate, oldGQL }()

	root := t.TempDir()
	a, err := newTwitchAuth(root, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.Import(context.Background(), testBrowserToken)
	if err != nil {
		t.Fatalf("HTTP 200 expires_in=0 must not reject first-party auth: %v", err)
	}
	if !st.Connected || st.Login != "viewername" || !st.ExpiryUnknown || !st.ExpiresAt.IsZero() {
		t.Fatalf("incorrect provisional status: %+v", st)
	}
	if a.token() != testBrowserToken {
		t.Fatal("live token must remain available for playback")
	}
	payload, _ := json.Marshal(st)
	if strings.Contains(string(payload), testBrowserToken) {
		t.Fatal("status leaked secret token")
	}

	// The token and the unknown expiration should survive application restarts.
	a, err = newTwitchAuth(root, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Status().Connected || !a.Status().ExpiryUnknown || a.token() != testBrowserToken {
		t.Fatalf("restart lost session: %+v", a.Status())
	}
	a.ValidateCurrent(context.Background())
	if !a.Status().Connected || a.Status().Warning != "" {
		t.Fatalf("hourly check rejected HTTP 200 expires_in=0: %+v", a.Status())
	}

	info, err := twitchResolveWithAuth(context.Background(), server.Client(), "https://twitch.tv/viewername", a)
	if err != nil || !info.Live || playbackRequests.Load() != 1 || a.Status().Playback != "accepted" {
		t.Fatalf("authorized playback failed: info=%+v err=%v status=%+v", info, err, a.Status())
	}

	// Expiration timestamps are advisory: a previously stored TTL can be
	// outdated while the actual browser session still works.
	a.mu.Lock()
	a.creds.ExpiresAt = time.Now().Add(-time.Hour)
	a.mu.Unlock()
	if a.token() != testBrowserToken || !a.Status().Connected || strings.Contains(a.Status().Warning, "истекла") {
		t.Fatal("stored expiry timestamp incorrectly deactivated live cookie")
	}

	// Only an explicit Twitch rejection clears the session.
	revoked.Store(true)
	a.ValidateCurrent(context.Background())
	if a.Status().Connected || a.token() != "" {
		t.Fatalf("401 did not revoke browser session: %+v", a.Status())
	}
	if _, err := os.Stat(filepath.Join(root, "twitch_session.json")); !os.IsNotExist(err) {
		t.Fatalf("revoked token remained on disk: %v", err)
	}
}
