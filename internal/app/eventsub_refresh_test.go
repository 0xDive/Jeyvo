package app

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventSubHelix401RefreshDoesNotCancelItsOwnSocket(t *testing.T) {
	var calls atomic.Int32
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == eventSubTokenURL {
			return eventSubTestResponse(r, 200, `{"access_token":"rotated","refresh_token":"rotated-refresh","expires_in":14400}`), nil
		}
		if calls.Add(1) == 1 {
			return eventSubTestResponse(r, 401, `{}`), nil
		}
		if r.Header.Get("Authorization") != "Bearer rotated" {
			t.Error("retry did not use fresh OAuth")
		}
		return eventSubTestResponse(r, 202, `{}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired", Refresh: "previous"}
	saveEventSubTestToken(t, es, old)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	es.mu.Lock()
	es.liveCancel = cancel
	es.mu.Unlock()
	if err := es.subscribe(ctx, old, "session", "123", "stream.online"); err != nil {
		t.Fatalf("subscription after 401: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("OAuth rotation disconnected a healthy websocket")
	}
	if calls.Load() != 2 || es.credentials().Access != "rotated" || es.Status().LastTokenRefresh.IsZero() {
		t.Fatal("token rotation was not stored and reused")
	}
}

func TestEventSubProactiveExpirySurvivesRestart(t *testing.T) {
	var refreshes atomic.Int32
	transport := deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == eventSubTokenURL {
			refreshes.Add(1)
			return eventSubTestResponse(r, 200, `{"access_token":"next","refresh_token":"next-refresh","expires_in":18000}`), nil
		}
		if r.URL.String() == eventSubValidateURL {
			if r.Header.Get("Authorization") != "OAuth next" {
				t.Errorf("validated wrong access token")
			}
			return eventSubTestResponse(r, 200, `{"client_id":"`+testEventSubClientID+`","login":"viewer","expires_in":18000}`), nil
		}
		t.Errorf("unexpected endpoint %s", r.URL.String())
		return eventSubTestResponse(r, 404, `{}`), nil
	})
	dir := t.TempDir()
	es, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	saveEventSubTestToken(t, es, eventSubToken{ClientID: testEventSubClientID, Access: "old", Refresh: "previous", ExpiresAt: time.Now().Add(3 * time.Minute)})
	restored, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if err = restored.validateCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("expected one proactive refresh, got %d", refreshes.Load())
	}
	if !strings.HasPrefix(restored.Status().AuthState, "validated") || restored.Status().ExpiresAt.Before(time.Now().Add(time.Hour)) {
		t.Fatal("expires_in was not persisted")
	}
	reloaded, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.credentials().Access != "next" || reloaded.credentials().Refresh != "next-refresh" {
		t.Fatal("rotation lost on restart")
	}
	if err = reloaded.validateCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	if refreshes.Load() != 1 {
		t.Fatal("restarted credentials caused repeated refresh")
	}
}
