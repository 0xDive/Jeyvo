package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/privatefile"
)

const testEventSubClientID = "abcdefghijklmnopqrstuvxy"

func eventSubTestResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}
}
func saveEventSubTestToken(t *testing.T, es *eventSubService, creds eventSubToken) {
	t.Helper()
	b, err := json.Marshal(creds)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.Write(es.file, b); err != nil {
		t.Fatal(err)
	}
	es.mu.Lock()
	es.creds = creds
	es.status = EventSubStatus{Connected: true, ClientID: creds.ClientID}
	es.mu.Unlock()
}
func TestEventSubRestartRefreshesExpiredOAuthAndPersistsRotation(t *testing.T) {
	var validationCalls, refreshCalls atomic.Int32
	transport := deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.String() == eventSubValidateURL:
			validationCalls.Add(1)
			if r.Header.Get("Authorization") == "OAuth expired-access" {
				return eventSubTestResponse(r, 401, `{"status":401}`), nil
			}
			if r.Header.Get("Authorization") != "OAuth rotated-access" {
				t.Errorf("wrong validation token")
			}
			return eventSubTestResponse(r, 200, `{"client_id":"`+testEventSubClientID+`","login":"bot_name","expires_in":13600}`), nil
		case r.URL.String() == eventSubTokenURL:
			refreshCalls.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("refresh_token") != "previous-refresh" {
				t.Errorf("wrong refresh token")
			}
			return eventSubTestResponse(r, 200, `{"access_token":"rotated-access","refresh_token":"rotated-refresh"}`), nil
		default:
			t.Errorf("unexpected request %s", r.URL)
			return eventSubTestResponse(r, 404, `{}`), nil
		}
	})
	dir := t.TempDir()
	es, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	saveEventSubTestToken(t, es, eventSubToken{ClientID: testEventSubClientID, Access: "expired-access", Refresh: "previous-refresh"})
	restarted, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.validateCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := restarted.Status()
	if !st.Connected || st.AuthState != "validated" || st.User != "bot_name" || st.LastValidated.IsZero() {
		t.Fatalf("status after restart: %+v", st)
	}
	if refreshCalls.Load() != 1 || validationCalls.Load() != 2 {
		t.Fatalf("refresh/validate %d/%d", refreshCalls.Load(), validationCalls.Load())
	}
	if err := restarted.validateCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	if refreshCalls.Load() != 1 || validationCalls.Load() != 2 {
		t.Fatal("validation not throttled")
	}
	reloaded, err := newEventSubService(dir, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.credentials().Access != "rotated-access" || reloaded.credentials().Refresh != "rotated-refresh" || reloaded.credentials().User != "bot_name" {
		t.Fatal("rotated credentials not durable")
	}
}
func TestEventSubHelix401RetriesAndReusesRotatedToken(t *testing.T) {
	var refreshCalls, helixCalls atomic.Int32
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "id.twitch.tv" {
			refreshCalls.Add(1)
			return eventSubTestResponse(r, 200, `{"access_token":"fresh-access","refresh_token":"fresh-refresh"}`), nil
		}
		helixCalls.Add(1)
		if r.Header.Get("Authorization") == "Bearer expired-access" {
			return eventSubTestResponse(r, 401, `{}`), nil
		}
		if r.Header.Get("Authorization") != "Bearer fresh-access" {
			t.Errorf("unexpected header")
		}
		if r.URL.Path == "/helix/users" {
			return eventSubTestResponse(r, 200, `{"data":[{"id":"712"}]}`), nil
		}
		return eventSubTestResponse(r, 404, `{}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	creds := eventSubToken{ClientID: testEventSubClientID, Access: "expired-access", Refresh: "previous-refresh"}
	saveEventSubTestToken(t, es, creds)
	id, err := es.twitchUserID(context.Background(), creds, "stintik")
	if err != nil || id != "712" {
		t.Fatalf("twitchUserID: %q %v", id, err)
	}
	if refreshCalls.Load() != 1 || helixCalls.Load() != 2 {
		t.Fatalf("calls refresh=%d helix=%d", refreshCalls.Load(), helixCalls.Load())
	}
	status := es.Status()
	if strings.Contains(strings.ToLower(status.Error), "access") || strings.Contains(strings.ToLower(status.Error), "refresh") {
		t.Fatal("token leaked through status")
	}
}
func TestEventSubConcurrentPublicRefreshSingleUse(t *testing.T) {
	var n atomic.Int32
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != eventSubTokenURL {
			t.Errorf("unexpected endpoint")
		}
		n.Add(1)
		time.Sleep(40 * time.Millisecond)
		return eventSubTestResponse(r, 200, `{"access_token":"new-access","refresh_token":"new-refresh"}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired-access", Refresh: "one-time-refresh"}
	saveEventSubTestToken(t, es, old)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := es.refresh(context.Background(), old); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("public refresh token reused %d times", n.Load())
	}
}
func TestEventSubInvalidRefreshExplainsReauthorization(t *testing.T) {
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != eventSubTokenURL {
			t.Errorf("unexpected endpoint")
		}
		return eventSubTestResponse(r, http.StatusBadRequest, `{"message":"Invalid refresh token"}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired-access", Refresh: "invalid-refresh"}
	saveEventSubTestToken(t, es, old)
	err = es.refresh(context.Background(), old)
	if err == nil || !strings.Contains(err.Error(), "повторная авторизация") {
		t.Fatalf("wrong error: %v", err)
	}
	if strings.Contains(err.Error(), "invalid-refresh") {
		t.Fatal("sensitive token leaked")
	}
}
func TestEventSubHelixPayloadRetrySurvivesRotation(t *testing.T) {
	var calls atomic.Int32
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL == nil {
			t.Error("nil URL")
		}
		if r.URL.Host == "id.twitch.tv" {
			return eventSubTestResponse(r, 200, `{"access_token":"updated","refresh_token":"rotated"}`), nil
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong subscription request")
		}
		data, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(data), `"session_id":"test-session"`) {
			t.Error("subscription payload lost on retry")
		}
		if calls.Add(1) == 1 {
			return eventSubTestResponse(r, 401, `{}`), nil
		}
		return eventSubTestResponse(r, 202, `{}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	old := eventSubToken{ClientID: testEventSubClientID, Access: "expired-access", Refresh: "previous"}
	saveEventSubTestToken(t, es, old)
	if err := es.subscribe(context.Background(), old, "test-session", "101", "stream.online"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("subscription not retried")
	}
}
