package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func jsonFields(kv map[string]any) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(kv))
	for k, v := range kv {
		out[k], _ = json.Marshal(v)
	}
	return out
}

func TestRemoteWebDefaultLocalAndKeyIsolation(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if remoteMode(st.read().Settings) != "local" || st.hasRemoteAccessKey() {
		t.Fatal("remote access enabled by default")
	}
	if _, err := st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "proxy", "remote_access_origin": "https://sw.example.com"})); err == nil {
		t.Fatal("remote access enabled without key")
	}
	key, err := st.rotateRemoteAccessKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 43 || !st.verifyRemoteAccessKey(key) {
		t.Fatal("weak key or invalid hash")
	}
	secret, err := os.ReadFile(filepath.Join(dir, "remote_access.secret"))
	if err != nil || bytes.Contains(secret, []byte(key)) {
		t.Fatalf("secret leaked in key file: %v", err)
	}
	if err := st.patchInvalidRemoteTest(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "proxy", "remote_access_origin": "https://sw.example.com", "remote_access_port": 8766})); err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || bytes.Contains(state, []byte(key)) || bytes.Contains(state, secret) {
		t.Fatal("secret leaked to settings JSON")
	}
	backup := snapshotForBackup(st)
	if backup.Settings.RemoteAccessMode != "local" || backup.Settings.RemoteAccessOrigin != "" {
		t.Fatal("backup would activate remote access on restore")
	}
	st2, err := newStore(dir)
	if err != nil || !st2.verifyRemoteAccessKey(key) {
		t.Fatal("key not preserved across restart", err)
	}
	newKey, err := st.rotateRemoteAccessKey()
	if err != nil || newKey == key || st.verifyRemoteAccessKey(key) || !st.verifyRemoteAccessKey(newKey) {
		t.Fatal("rotation left old key active", err)
	}
	if err := st.revokeRemoteAccessKey(); err != nil {
		t.Fatal(err)
	}
	if st.hasRemoteAccessKey() || remoteMode(st.read().Settings) != "local" || st.verifyRemoteAccessKey(newKey) {
		t.Fatal("revoke did not disable remote mode and secret")
	}
	reopened, err := newStore(dir)
	if err != nil || reopened.hasRemoteAccessKey() || remoteMode(reopened.read().Settings) != "local" {
		t.Fatal("revoke did not survive restart", err)
	}
}

func (st *Store) patchInvalidRemoteTest() error {
	for _, tc := range []map[string]any{
		{"remote_access_origin": "http://sw.example.com"},
		{"remote_access_origin": "https://127.0.0.1"},
		{"remote_access_origin": "https://sw.example.com/evil"},
		{"remote_access_origin": "https://sw.example.com?secret=1"},
		{"remote_access_origin": "https://sw.example.com@evil.com"},
		{"remote_access_port": 80},
		{"remote_access_mode": "public"},
		{"remote_tailscale_ip": "192.168.1.10"},
	} {
		if _, err := st.patchSettings(jsonFields(tc)); err == nil {
			return &testFailure{"accepted invalid remote setting"}
		}
	}
	return nil
}

type testFailure struct{ text string }

func (f *testFailure) Error() string { return f.text }

func TestRemoteProxyIsolatedListenerAndAuthorization(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.rotateRemoteAccessKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "proxy", "remote_access_origin": "https://panel.example.com", "remote_access_port": 8766})); err != nil {
		t.Fatal(err)
	}
	st.setRemoteRuntime(remoteWebRuntime{Mode: "proxy", Port: 8766, Address: "127.0.0.1:8766", Origin: "https://panel.example.com"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	local := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer local.Close()
	remote := httptest.NewServer(newRemoteHandler(st, m, http.DefaultClient, webui.Static(), remoteWebPolicy{mode: "proxy", port: 8766, origin: "https://panel.example.com"}))
	defer remote.Close()
	request := func(server *httptest.Server, host, origin, user, pass, method, path string) int {
		t.Helper()
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader(`{}`)
		}
		req, err := http.NewRequest(method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if user != "" {
			req.SetBasicAuth(user, pass)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if status := request(local, "127.0.0.1:8765", "", "", "", "GET", "/api/state"); status != 200 {
		t.Fatal("local panel failed", status)
	}
	if status := request(local, "panel.example.com", "", "jeyvo", key, "GET", "/api/state"); status != 403 {
		t.Fatal("proxy leaked into local listener", status)
	}
	for _, path := range []string{"/", "/api/state", "/api/recordings/missing/video"} {
		if status := request(remote, "panel.example.com", "", "", "", "GET", path); status != 401 {
			t.Fatal("unprotected remote route", path, status)
		}
	}
	for _, username := range []string{"jeyvo", "jeyvo"} {
		if status := request(remote, "panel.example.com", "https://panel.example.com", username, key, "GET", "/api/state"); status != 200 {
			t.Fatalf("authorized remote rejected for %s: %d", username, status)
		}
	}
	for _, tc := range []struct {
		host, origin, user, pass string
		status                   int
	}{
		{"127.0.0.1:8766", "", "jeyvo", key, 403},
		{"evil.example.com", "", "jeyvo", key, 403},
		{"panel.example.com", "https://evil.example", "jeyvo", key, 403},
		{"panel.example.com", "http://panel.example.com", "jeyvo", key, 403},
		{"panel.example.com", "", "admin", key, 401},
		{"panel.example.com", "", "jeyvo", "wrong", 401},
	} {
		if code := request(remote, tc.host, tc.origin, tc.user, tc.pass, "GET", "/api/state"); code != tc.status {
			t.Fatalf("wrong authorization: %+v -> %d", tc, code)
		}
	}
	if code := request(remote, "panel.example.com", "", "jeyvo", key, "POST", "/api/access/key/rotate"); code != 403 {
		t.Fatal("remote key rotation allowed", code)
	}
	if code := request(remote, "panel.example.com", "", "jeyvo", key, "POST", "/api/access/key/revoke"); code != 403 {
		t.Fatal("remote key revoke allowed", code)
	}
	if code := request(remote, "panel.example.com", "", "jeyvo", key, "POST", "/api/twitch/extension/complete"); code != 404 {
		t.Fatal("remote browser session pairing allowed", code)
	}
	// A user who has the remote key can operate Jeyvo, but must not
	// remotely reconfigure the listener or move it to an unsafe address.
	for _, payload := range []string{
		`{"remote_access_mode":"local"}`,
		`{"remote_access_origin":"https://attacker.example"}`,
		`{"remote_access_port":9999}`,
	} {
		req, err := http.NewRequest(http.MethodPatch, remote.URL+"/api/settings", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "panel.example.com"
		req.Header.Set("Origin", "https://panel.example.com")
		req.Header.Set("Content-Type", "application/json")
		req.SetBasicAuth("jeyvo", key)
		response, err := remote.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("remote panel could modify remote access with %s: %d", payload, response.StatusCode)
		}
	}
	// Closing access must take effect without waiting for the restarted listener.
	if _, err := st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "local"})); err != nil {
		t.Fatal(err)
	}
	if code := request(remote, "panel.example.com", "", "jeyvo", key, "GET", "/api/state"); code != 403 {
		t.Fatal("remote access stayed open after disabling", code)
	}
	if code := request(local, "127.0.0.1:8765", "", "", "", "GET", "/api/state"); code != 200 {
		t.Fatal("disabling remote affected local", code)
	}
}

func TestTailscalePolicyPeerAndHost(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.rotateRemoteAccessKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.patchSettings(jsonFields(map[string]any{"remote_access_mode": "tailscale", "remote_access_port": 8766, "remote_tailscale_ip": "100.101.102.103"})); err != nil {
		t.Fatal(err)
	}
	policy := remoteWebPolicy{mode: "tailscale", port: 8766, ip: "100.101.102.103"}
	for _, test := range []struct {
		ip, host, origin string
		allow            bool
	}{
		{"100.100.99.98:4921", "100.101.102.103:8766", "http://100.101.102.103:8766", true},
		{"192.168.1.33:4921", "100.101.102.103:8766", "", false},
		{"127.0.0.1:4921", "100.101.102.103:8766", "", false},
		{"100.100.99.98:4921", "evil.example.com:8766", "", false},
		{"100.100.99.98:4921", "100.101.102.103:8766", "https://evil.example", false},
	} {
		req := httptest.NewRequest("GET", "http://100.101.102.103:8766/api/state", nil)
		req.RemoteAddr = test.ip
		req.Host = test.host
		req.SetBasicAuth("jeyvo", key)
		if test.origin != "" {
			req.Header.Set("Origin", test.origin)
		}
		if got := policy.allows(st, req); got != test.allow {
			t.Fatalf("tailnet policy incorrect %+v -> %v", test, got)
		}
	}
	if _, addr, err := configuredRemoteWebPolicy(st.read().Settings, 8765); err != nil || addr != "100.101.102.103:8766" {
		t.Fatalf("wrong tailscale bind: %q %v", addr, err)
	}
}
