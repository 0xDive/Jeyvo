package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/updater"
)

func TestUpdatePreferencesLocalOnlyAndValidated(t *testing.T) {
	dir := t.TempDir()
	api := &API{updates: updater.New(dir, "1.0.0")}
	request := func(remote bool, data string, method string) int {
		t.Helper()
		api.remote = remote
		req := httptest.NewRequest(method, "http://localhost/api/updates/preferences", strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		if !api.routeUpdates(res, req) {
			t.Fatal("route not handled")
		}
		return res.Code
	}
	if c := request(true, `{"auto_download":true}`, http.MethodPost); c != 403 {
		t.Fatalf("remote setting allowed: %d", c)
	}
	for _, raw := range []string{`{}`, `{"auto_download":null}`, `{"auto_download":1}`, `{"auto_download":"true"}`, `{"auto_download":true,"other":1}`} {
		if c := request(false, raw, http.MethodPost); c != 400 {
			t.Errorf("accepted %s: %d", raw, c)
		}
	}
	if c := request(false, `{"auto_download":true}`, http.MethodGet); c != 405 {
		t.Fatalf("accepted GET: %d", c)
	}
	if c := request(false, `{"auto_download":true}`, http.MethodPost); c != 200 {
		t.Fatalf("rejected valid preference: %d", c)
	}
	if !updater.New(dir, "1.0.0").Snapshot().AutoDownload {
		t.Fatal("preference not persisted")
	}
}

func TestUpdateDownloadFileBlocksRemoteAndUnstagedData(t *testing.T) {
	for _, remote := range []bool{false, true} {
		a := &API{updates: updater.New(t.TempDir(), "1.0.0"), remote: remote}
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/updates/file", nil)
		w := httptest.NewRecorder()
		if !a.routeUpdates(w, req) {
			t.Fatal("file route was not handled")
		}
		want := 409
		if remote {
			want = 403
		}
		if w.Code != want {
			t.Errorf("remote=%v code=%d want=%d", remote, w.Code, want)
		}
	}
}
