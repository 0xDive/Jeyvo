package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventSubRevokedRefreshStopsRequestsAcrossRestart(t *testing.T) {
	var requests atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if r.URL.String() != eventSubTokenURL {
			t.Errorf("unexpected OAuth call: %s", r.URL)
		}
		return eventSubTestResponse(r, 400, `{"message":"Invalid refresh token"}`), nil
	})}
	dir := t.TempDir()
	es, err := newEventSubService(dir, client)
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired", Refresh: "revoked"}
	saveEventSubTestToken(t, es, old)
	err = es.refresh(context.Background(), old)
	if !errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("expected permanent error: %v", err)
	}
	if err := es.refresh(context.Background(), old); !errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("second refresh must stay blocked: %v", err)
	}
	if err := es.validateCredentials(context.Background()); !errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("validation must stay blocked: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("revoked token reused %d times", n)
	}
	status := es.Status()
	if status.Connected || status.ConnectionState != "reauthorization_required" || status.AuthState != "reauthorization_required" || !strings.Contains(status.Error, "повторная авторизация") {
		t.Fatalf("wrong status %+v", status)
	}
	restored, err := newEventSubService(dir, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.validateCredentials(context.Background()); !errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("restarted service retried revocation: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("restarted service made %d refresh requests", n)
	}
	if !restored.credentials().ReauthorizationRequired {
		t.Fatal("permanent flag lost after restart")
	}
	if state := restored.Status().ConnectionState; state != "reauthorization_required" {
		t.Fatalf("wrong restarted state: %s", state)
	}
}

func TestEventSubTransientRefreshErrorsRemainRetryable(t *testing.T) {
	var requests atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return eventSubTestResponse(r, 503, `{"message":"maintenance"}`), nil
	})}
	es, err := newEventSubService(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired", Refresh: "valid"}
	saveEventSubTestToken(t, es, old)
	for i := 0; i < 2; i++ {
		err = es.refresh(context.Background(), old)
		if errors.Is(err, errEventSubReauthorizationRequired) || err == nil {
			t.Fatalf("transient became terminal: %v", err)
		}
	}
	if n := requests.Load(); n != 2 {
		t.Fatalf("wanted two transient attempts, got %d", n)
	}
	if es.credentials().ReauthorizationRequired {
		t.Fatal("503 must not set terminal state")
	}
}

func TestEventSubQuietRetryLimiter(t *testing.T) {
	l := eventSubRetryLimiter{}
	start := time.Date(2026, 10, 22, 10, 0, 0, 0, time.UTC)
	if yes, _ := l.changed(start, "network down"); !yes {
		t.Fatal("first error not emitted")
	}
	for i := 1; i <= 120; i++ {
		if yes, _ := l.changed(start.Add(time.Duration(i)*10*time.Second), "network down"); yes {
			t.Fatal("duplicate emitted too early")
		}
	}
	if yes, skipped := l.changed(start.Add(16*time.Minute), "different error"); !yes || skipped != 120 {
		t.Fatalf("change not emitted: %t %d", yes, skipped)
	}
	if yes, skipped := l.changed(start.Add(77*time.Minute), "different error"); !yes || skipped != 0 {
		t.Fatalf("hourly summary missing: %t %d", yes, skipped)
	}
	l.reset()
	if yes, _ := l.changed(start, "network down"); !yes {
		t.Fatal("reset ineffective")
	}
}

func TestEventSubChatSkipsRevokedCredentials(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	es.mu.Lock()
	es.creds = eventSubToken{ClientID: testEventSubClientID, Access: "expired", Refresh: "revoked", User: "user", ReauthorizationRequired: true}
	es.mu.Unlock()
	_, err = es.twitchSelfLogin(context.Background())
	if !errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("chat did not respect stop: %v", err)
	}
}

func TestEventSubNewDeviceLoginClearsRevokedState(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case eventSubDeviceURL:
			return eventSubTestResponse(r, 200, `{"device_code":"device","user_code":"TEST-CODE","verification_uri":"https://www.twitch.tv/activate","expires_in":60,"interval":1}`), nil
		case eventSubTokenURL:
			calls.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
				t.Errorf("old refresh token used: %v", r.Form)
			}
			return eventSubTestResponse(r, 200, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`), nil
		case eventSubValidateURL:
			if r.Header.Get("Authorization") != "OAuth new-access" {
				t.Errorf("wrong access after reauth")
			}
			return eventSubTestResponse(r, 200, `{"client_id":"`+testEventSubClientID+`","login":"newuser","expires_in":3600}`), nil
		default:
			t.Errorf("unexpected endpoint %s", r.URL.String())
			return eventSubTestResponse(r, 404, `{}`), nil
		}
	})}
	dir := t.TempDir()
	es, err := newEventSubService(dir, client)
	if err != nil {
		t.Fatal(err)
	}
	creds := eventSubToken{ClientID: testEventSubClientID, Access: "old-access", Refresh: "old-refresh", ReauthorizationRequired: true}
	saveEventSubTestToken(t, es, creds)
	// Load the persisted invalid marker, then start the normal device login.
	es, err = newEventSubService(dir, client)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := es.Begin(context.Background(), testEventSubClientID)
	if err != nil || !pending.Pending {
		t.Fatalf("cannot reauthorize invalid token: %+v %v", pending, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if es.credentials().Access == "new-access" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if es.credentials().Access != "new-access" || es.credentials().ReauthorizationRequired {
		t.Fatalf("login did not replace revoked tokens: %+v", es.Status())
	}
	if calls.Load() != 1 {
		t.Fatalf("device flow requests %d", calls.Load())
	}
	if err := es.validateCredentials(context.Background()); err != nil {
		t.Fatalf("new oauth rejected: %v", err)
	}
	again, err := newEventSubService(dir, client)
	if err != nil || again.credentials().ReauthorizationRequired || again.credentials().Refresh != "new-refresh" {
		t.Fatalf("rotated credentials not persisted: %v", err)
	}
}
