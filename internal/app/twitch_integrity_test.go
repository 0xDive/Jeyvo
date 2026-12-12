package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
	"github.com/0xDive/jeyvo/internal/webui"
)

func fakeIntegrity(t *testing.T) func(context.Context, string, string, string) (twitchIntegrityCredential, error) {
	t.Helper()
	return func(ctx context.Context, root, channel, session string) (twitchIntegrityCredential, error) {
		if channel != "viewername" && channel != "twitch" {
			t.Errorf("wrong channel: %s", channel)
		}
		if session != "" && session != testBrowserToken {
			t.Errorf("unexpected session")
		}
		return twitchIntegrityCredential{Token: strings.Repeat("a", 128), DeviceID: strings.Repeat("b", 32), ExpiresAt: time.Now().Add(4 * time.Hour)}, nil
	}
}

func TestTwitchIntegrityCachePermissionsAndSessionBinding(t *testing.T) {
	original := acquireIntegrityInBrowser
	defer func() { acquireIntegrityInBrowser = original }()
	var calls atomic.Int32
	acquireIntegrityInBrowser = func(ctx context.Context, root, channel, session string) (twitchIntegrityCredential, error) {
		calls.Add(1)
		return fakeIntegrity(t)(ctx, root, channel, session)
	}
	valid := mockValidateServer(t)
	defer valid.Close()
	old := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = old }()
	root := t.TempDir()
	a, err := newTwitchAuth(root, valid.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	if err = a.refreshIntegrity(context.Background(), "viewername", true); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("browser must open exactly once")
	}
	ci := a.Status().Integrity
	if ci.State != "ready" || ci.ExpiresAt.IsZero() {
		t.Fatalf("invalid status: %+v", ci)
	}
	if headers, ok := a.integrityHeaders(); !ok || headers["Client-Integrity"] != strings.Repeat("a", 128) || headers["Device-Id"] != strings.Repeat("b", 32) {
		t.Fatal("wrong playback headers")
	}
	data, err := privatefile.Read(filepath.Join(root, "twitch_integrity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		stat, err := os.Stat(filepath.Join(root, "twitch_integrity.json"))
		if err != nil {
			t.Fatal(err)
		}
		if stat.Mode().Perm() != 0600 {
			t.Fatalf("permissions %s", stat.Mode())
		}
	}
	serialized, _ := json.Marshal(a.Status())
	if bytes.Contains(serialized, []byte(strings.Repeat("a", 128))) || bytes.Contains(serialized, []byte(testBrowserToken)) || bytes.Contains(serialized, []byte(strings.Repeat("b", 32))) {
		t.Fatal("secret exposed in status")
	}
	var saved twitchIntegrityCredential
	if err = json.Unmarshal(data, &saved); err != nil || saved.SessionHash != twitchSessionFingerprint(testBrowserToken) {
		t.Fatal("cache not tied to login")
	}
	a2, err := newTwitchAuth(root, valid.Client())
	if err != nil {
		t.Fatal(err)
	}
	if a2.Status().Integrity.State != "ready" {
		t.Fatal("cache not reloaded")
	}
	if err = a2.refreshIntegrity(context.Background(), "viewername", false); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("unexpired cache should be reused")
	}
	if _, err = a2.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	if a2.Status().Integrity.State != "missing" {
		t.Fatal("login must invalidate CI")
	}
	if _, err = os.Stat(filepath.Join(root, "twitch_integrity.json")); !os.IsNotExist(err) {
		t.Fatal("old CI persisted across re-login")
	}
	if err = a2.refreshIntegrity(context.Background(), "viewername", true); err != nil {
		t.Fatal(err)
	}
	if err = a2.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "twitch_integrity.json")); !os.IsNotExist(err) {
		t.Fatal("CI persisted across logout")
	}
}

func TestTwitchIntegrityRetryAndPreserveAnonymousFallback(t *testing.T) {
	prev := acquireIntegrityInBrowser
	defer func() { acquireIntegrityInBrowser = prev }()
	var calls atomic.Int32
	acquireIntegrityInBrowser = func(ctx context.Context, root, channel, session string) (twitchIntegrityCredential, error) {
		calls.Add(1)
		return fakeIntegrity(t)(ctx, root, channel, session)
	}
	valid := mockValidateServer(t)
	defer valid.Close()
	prevValidate := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = prevValidate }()
	a, _ := newTwitchAuth(t.TempDir(), valid.Client())
	if _, err := a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	var missing, accepted atomic.Int32
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "OAuth "+testBrowserToken {
			t.Error("lost login")
		}
		if r.Header.Get("Client-Integrity") == "" {
			missing.Add(1)
			w.WriteHeader(403)
			return
		}
		if r.Header.Get("Client-Integrity") != strings.Repeat("a", 128) || r.Header.Get("Device-Id") != strings.Repeat("b", 32) {
			t.Error("wrong CI header pair")
		}
		accepted.Add(1)
		fmt.Fprint(w, `{"data":{"streamPlaybackAccessToken":{"value":"test","signature":"sig"}}}`)
	}))
	defer gql.Close()
	prevGQL := twitchGQL
	twitchGQL = gql.URL
	defer func() { twitchGQL = prevGQL }()
	info, err := twitchResolveWithAuth(context.Background(), gql.Client(), "https://www.twitch.tv/viewername", a)
	if err != nil || !info.Live {
		t.Fatalf("CI retry failed: %+v %v", info, err)
	}
	if missing.Load() != 2 || accepted.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("unexpected GQL flow: %d/%d browser=%d", missing.Load(), accepted.Load(), calls.Load())
	}
	if a.Status().Playback != "accepted" {
		t.Fatal("expected authenticated playback")
	}
	_, err = twitchResolveWithAuth(context.Background(), gql.Client(), "https://www.twitch.tv/viewername", a)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("cached CI not used: %v", err)
	}
}

func TestTwitchIntegrityFailureCooldownAndFallback(t *testing.T) {
	prev := acquireIntegrityInBrowser
	defer func() { acquireIntegrityInBrowser = prev }()
	var calls atomic.Int32
	acquireIntegrityInBrowser = func(ctx context.Context, root, channel, session string) (twitchIntegrityCredential, error) {
		calls.Add(1)
		return twitchIntegrityCredential{}, errors.New("sensitive details must not escape")
	}
	valid := mockValidateServer(t)
	defer valid.Close()
	prevValidate := twitchValidateEndpoint
	twitchValidateEndpoint = valid.URL + "/validate"
	defer func() { twitchValidateEndpoint = prevValidate }()
	a, _ := newTwitchAuth(t.TempDir(), valid.Client())
	if _, err := a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(403)
			return
		}
		io.WriteString(w, `{"data":{"streamPlaybackAccessToken":{"value":"public","signature":"sig"}}}`)
	}))
	defer gql.Close()
	prevGQL := twitchGQL
	twitchGQL = gql.URL
	defer func() { twitchGQL = prevGQL }()
	for i := 0; i < 2; i++ {
		info, err := twitchResolveWithAuth(context.Background(), gql.Client(), "https://twitch.tv/viewername", a)
		if err != nil || !info.Live {
			t.Fatalf("anonymous fallback: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("cooldown failed, %d Chrome launches", calls.Load())
	}
	if a.Status().Playback != "fallback" {
		t.Fatal("fallback state not set")
	}
	statusJSON, _ := json.Marshal(a.Status())
	if bytes.Contains(statusJSON, []byte("sensitive")) || bytes.Contains(statusJSON, []byte(testBrowserToken)) {
		t.Fatal("error leaked credentials")
	}
}

func TestTwitchIntegrityExplicitRefreshAPIAndConcurrentRequests(t *testing.T) {
	before := acquireIntegrityInBrowser
	defer func() { acquireIntegrityInBrowser = before }()
	started := make(chan struct{})
	release := make(chan struct{})
	acquireIntegrityInBrowser = func(ctx context.Context, root, channel, session string) (twitchIntegrityCredential, error) {
		close(started)
		select {
		case <-release:
			return fakeIntegrity(t)(ctx, root, channel, session)
		case <-ctx.Done():
			return twitchIntegrityCredential{}, ctx.Err()
		}
	}
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, store, &http.Client{Timeout: 2 * time.Second})
	m.auth, _ = newTwitchAuth(root, m.client)
	defer func() { cancel(); m.wait() }()
	srv := httptest.NewServer(newHandler(store, m, m.client, webui.Static()))
	defer srv.Close()
	resp, err := srv.Client().Post(srv.URL+"/api/twitch/integrity/refresh", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 202 {
		t.Fatalf("refresh status %d", resp.StatusCode)
	}
	resp.Body.Close()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("browser refresh was not started")
	}
	resp, err = srv.Client().Post(srv.URL+"/api/twitch/integrity/refresh", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 409 {
		t.Fatalf("busy refresh status %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp, err = srv.Client().Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(data, []byte(`"state":"refreshing"`)) || bytes.Contains(data, []byte(strings.Repeat("a", 128))) {
		t.Fatal("bad UI state")
	}
	close(release)
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if m.auth.Status().Integrity.State == "ready" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("manual refresh never finished")
}

func TestTwitchIntegrityOfflineDoesNotOpenBrowser(t *testing.T) {
	old := acquireIntegrityInBrowser
	defer func() { acquireIntegrityInBrowser = old }()
	acquireIntegrityInBrowser = func(context.Context, string, string, string) (twitchIntegrityCredential, error) {
		t.Fatal("Chrome launched for offline channel")
		return twitchIntegrityCredential{}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"streamPlaybackAccessToken":null}}`)
	}))
	defer srv.Close()
	oldGQL := twitchGQL
	twitchGQL = srv.URL
	defer func() { twitchGQL = oldGQL }()
	a, _ := newTwitchAuth(t.TempDir(), srv.Client())
	result, err := twitchResolveWithAuth(context.Background(), srv.Client(), "https://twitch.tv/viewername", a)
	if err != nil || result.Live {
		t.Fatalf("offline not detected %+v %v", result, err)
	}
}

func TestTwitchIntegrityRejectsBadCache(t *testing.T) {
	root := t.TempDir()
	bad := twitchIntegrityCredential{Token: strings.Repeat("z", 64), DeviceID: strings.Repeat("y", 32), ExpiresAt: time.Now().Add(10 * time.Hour), SessionHash: "wrong-account"}
	data, _ := json.Marshal(bad)
	if err := os.WriteFile(filepath.Join(root, "twitch_integrity.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := newTwitchAuth(root, &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if auth.Status().Integrity.State != "missing" {
		t.Fatal("accepted a foreign session's CI")
	}
	if _, err := os.Stat(filepath.Join(root, "twitch_integrity.json")); !os.IsNotExist(err) {
		t.Fatal("invalid cache not deleted")
	}
}
