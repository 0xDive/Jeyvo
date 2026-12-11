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

// Not every Twitch HTTP 400 is an invalid refresh token. Misclassifying a
// transient server/configuration error permanently blocked all future chat.
func TestEventSubTemporaryBadRequestDoesNotRevoke(t *testing.T) {
	var calls atomic.Int32
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return eventSubTestResponse(r, 400, `{"message":"temporarily unavailable"}`), nil
		}
		return eventSubTestResponse(r, 200, `{"access_token":"fresh","refresh_token":"fresh-2","expires_in":14000}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	original := eventSubToken{ClientID: testEventSubClientID, Access: "old", Refresh: "refresh-one"}
	saveEventSubTestToken(t, es, original)
	if err = es.refresh(context.Background(), original); err == nil || errors.Is(err, errEventSubReauthorizationRequired) {
		t.Fatalf("transient failure marked terminal: %v", err)
	}
	if es.credentials().ReauthorizationRequired || es.credentials().Refresh != "refresh-one" {
		t.Fatal("temporary error erased credentials")
	}
	if err = es.refresh(context.Background(), original); err != nil {
		t.Fatal(err)
	}
	if es.credentials().Access != "fresh" || es.credentials().Refresh != "fresh-2" {
		t.Fatal("failed to recover after temporary OAuth error")
	}
	recovered, err := newEventSubService(es.dataDir, es.client)
	if err != nil || recovered.credentials().Refresh != "fresh-2" {
		t.Fatalf("new refresh token was not saved across restart: %v", err)
	}
}

func TestEventSubRefreshRecognizesPermanentVsTemporaryErrors(t *testing.T) {
	tests := []struct {
		status    int
		body      string
		permanent bool
	}{
		{400, `{"message":"Invalid refresh token"}`, true},
		{401, `{"message":"Unauthorized"}`, true},
		{400, `{"error":"invalid_grant"}`, true},
		{400, `{"message":"authorization service busy"}`, false},
		{400, `{"message":"invalid_client"}`, false},
		{429, `{"message":"rate limit"}`, false},
		{500, `{"message":"server error"}`, false},
		{400, `unknown response`, false},
	}
	for _, tc := range tests {
		if got := twitchRefreshTokenRevoked(tc.status, []byte(tc.body)); got != tc.permanent {
			t.Errorf("status %d %s: revoked=%v, want %v", tc.status, tc.body, got, tc.permanent)
		}
	}
}

func TestChatReconnectBackoffHasBound(t *testing.T) {
	if chatRetryDelay(1) != 5*time.Second || chatRetryDelay(100) != time.Minute {
		t.Fatal("chat reconnect delay out of bounds")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ok := waitForChatCredentials(ctx, func(context.Context) (eventSubToken, error) {
		t.Fatal("unexpected token fetch")
		return eventSubToken{}, nil
	}, sleepContext, func(error, time.Duration) {})
	if ok {
		t.Fatal("chat ignored cancelled recording")
	}
}

func TestEventSubRefreshErrorsNeverRevealStoredSecrets(t *testing.T) {
	secret := "secret-refresh-value"
	es, err := newEventSubService(t.TempDir(), &http.Client{Transport: deviceTransportFunc(func(r *http.Request) (*http.Response, error) {
		return eventSubTestResponse(r, 400, `{"message":"`+secret+`"}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	token := eventSubToken{ClientID: testEventSubClientID, Access: "secret-access", Refresh: secret}
	saveEventSubTestToken(t, es, token)
	err = es.refresh(context.Background(), token)
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), token.Access) {
		t.Fatalf("secret leaked in OAuth error: %v", err)
	}
}
