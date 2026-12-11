package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTwitchValidateReportsSafeAndSpecificErrors(t *testing.T) {
	cases := []struct {
		name, body, want string
		status           int
	}{
		{name: "missing_client_id", body: `{"login":"viewername","user_id":"789","expires_in":3600}`, want: "client_id"},
		{name: "missing_user", body: fmt.Sprintf(`{"client_id":%q,"expires_in":3600}`, twitchClientID), want: "login/user_id"},
		{name: "missing_expiry", body: fmt.Sprintf(`{"client_id":%q,"login":"viewername","user_id":"789"}`, twitchClientID), want: "expires_in"},
		{name: "negative_expiry", body: fmt.Sprintf(`{"client_id":%q,"login":"viewername","user_id":"789","expires_in":-1}`, twitchClientID), want: "expires_in < 0"},
		{name: "html", body: `<html>temporary bad gateway</html>`, want: "ожидался JSON"},
		{name: "401", status: http.StatusUnauthorized, want: "отклонил токен"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "OAuth "+testBrowserToken {
					t.Error("secret not passed securely via Authorization")
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			old := twitchValidateEndpoint
			twitchValidateEndpoint = server.URL
			defer func() { twitchValidateEndpoint = old }()
			a, err := newTwitchAuth(t.TempDir(), server.Client())
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.Import(context.Background(), testBrowserToken)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s: %v", tc.want, err)
			}
			if strings.Contains(err.Error(), testBrowserToken) || strings.Contains(err.Error(), "<html>") {
				t.Fatal("private token / response leaked into public error")
			}
			if tc.status == http.StatusUnauthorized && !errors.Is(err, errTwitchTokenRevoked) {
				t.Fatal("401 should be typed revoked error")
			}
			if a.Status().Connected {
				t.Fatal("failed validation connected account")
			}
		})
	}
}

func TestTwitchValidateCurrentKeepsSessionUnless(t *testing.T) {
	var incomplete atomic.Bool
	var revoked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if revoked.Load() {
			w.WriteHeader(401)
			return
		}
		if incomplete.Load() {
			_, _ = fmt.Fprintf(w, `{"client_id":%q,"login":"viewername","user_id":"789"}`, twitchClientID)
			return
		}
		_, _ = fmt.Fprintf(w, `{"client_id":%q,"login":"viewername","user_id":"789","expires_in":3600}`, twitchClientID)
	}))
	defer server.Close()
	original := twitchValidateEndpoint
	twitchValidateEndpoint = server.URL
	defer func() { twitchValidateEndpoint = original }()
	root := t.TempDir()
	a, err := newTwitchAuth(root, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Import(context.Background(), testBrowserToken); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "twitch_session.json")
	incomplete.Store(true)
	a.ValidateCurrent(context.Background())
	if !a.Status().Connected || !strings.Contains(a.Status().Warning, "expires_in") || a.token() == "" {
		t.Fatalf("transient validation failure discarded token: %+v", a.Status())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("session file unexpectedly removed: %v", err)
	}
	incomplete.Store(false)
	a.ValidateCurrent(context.Background())
	if !a.Status().Connected || a.Status().Warning != "" {
		t.Fatalf("recovery failed: %+v", a.Status())
	}
	revoked.Store(true)
	a.ValidateCurrent(context.Background())
	if a.Status().Connected {
		t.Fatal("explicit 401 must disconnect")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoked token kept in file: %v", err)
	}
}
