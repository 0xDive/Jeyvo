package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestRemoteRateLimitAndAudit(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.rotateRemoteAccessKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "proxy", "remote_access_origin": "https://panel.example.com"})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	remote := httptest.NewServer(newRemoteHandler(st, m, http.DefaultClient, webui.Static(), remoteWebPolicy{mode: "proxy", port: 8766, origin: "https://panel.example.com"}))
	defer remote.Close()
	call := func(username, password, path string) (int, string) {
		t.Helper()
		req, e := http.NewRequest("GET", remote.URL+path, nil)
		if e != nil {
			t.Fatal(e)
		}
		req.Host = "panel.example.com"
		if username != "" {
			req.SetBasicAuth(username, password)
		}
		res, e := remote.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.String()
	}
	for i := 0; i < 12; i++ {
		if code, _ := call("jeyvo", "wrong", "/api/state"); code != 401 {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	if code, _ := call("jeyvo", "wrong", "/api/state"); code != 429 {
		t.Fatalf("limit not applied: %d", code)
	}
	if code, _ := call("jeyvo", key, "/api/state"); code != 200 {
		t.Fatalf("correct key locked out: %d", code)
	}
	if code, _ := call("jeyvo", "wrong", "/api/state"); code != 401 {
		t.Fatalf("correct key didn't clear penalty: %d", code)
	}
	if code, _ := call("jeyvo", key, "/api/access/activity"); code != 403 {
		t.Fatalf("audit accessible remotely: %d", code)
	}
	result := st.accessAudit.summary()
	if result.Accepted != 2 || result.Throttled != 1 || result.Rejected != 13 {
		t.Fatalf("wrong stats: %+v", result)
	}
	if result.LastAccepted == nil || len(result.Events) > 40 {
		t.Fatalf("invalid audit state: %+v", result)
	}
	for _, entry := range result.Events {
		if strings.Contains(entry.Peer, key) || strings.Contains(entry.Peer, "/api/") || strings.Contains(entry.Peer, "wrong") {
			t.Fatal("audit leaked credentials")
		}
	}
}

func TestRemoteActivityBoundedAndPrivate(t *testing.T) {
	var a remoteAccessActivity
	now := time.Now()
	for i := 0; i < 170; i++ {
		a.record("proxy", "127.0.0.1:9000", "invalid_key", now)
	}
	got := a.summary()
	if got.Rejected != 170 || len(got.Events) != 40 || got.Events[0].Peer != "Туннель (пользовательский IP неизвестен)" {
		t.Fatalf("audit not bounded %+v", got)
	}
	if safeRemotePeer("100.64.0.1:9000", "tailscale") != "100.64.0.1" {
		t.Fatal("wrong tailscale peer")
	}
	if a.badCredential("127.0.0.1:9000", now) == true {
		t.Fatal("limited on first attempt")
	}
	if a.badCredential("127.0.0.1:9000", now.Add(70*time.Second)) {
		t.Fatal("failure window did not expire")
	}
}
