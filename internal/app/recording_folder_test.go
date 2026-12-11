package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The UI must be given the actual folder and capability, not an optimistic
// "opened" event from merely starting Explorer/xdg-open.
func TestRecordingFolderLocationAPI(t *testing.T) {
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "recordings", "Streamer")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "source 01.ts")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(Record{ID: "folder-4646", Status: "recording", SourceFiles: []Part{{Path: file}}}); err != nil {
		t.Fatal(err)
	}
	api := &API{store: store}
	run := func(method, id string, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/recordings/"+id+"/reveal", strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.recordingAction(w, r, id, "reveal")
		return w
	}
	response := run(http.MethodGet, "folder-4646", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", response.Code, response.Body.String())
	}
	var data struct {
		Folder  string `json:"folder"`
		HostOS  string `json:"host_os"`
		CanOpen bool   `json:"can_open_on_host"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.Folder != dir || data.HostOS != runtime.GOOS {
		t.Fatalf("unexpected location: %+v", data)
	}
	if strings.Contains(response.Body.String(), "opened") {
		t.Fatal("GET must not imply a visible window was opened")
	}
	if w := run(http.MethodGet, "absent", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing recording: %d", w.Code)
	}
	if w := run(http.MethodPut, "folder-4646", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method: %d", w.Code)
	}
	if w := run(http.MethodPost, "folder-4646", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("POST must require JSON: %d", w.Code)
	}
}

// A headless Linux server must not claim to have opened any desktop window.
func TestRecordingFolderHeadlessAndLauncherFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux xdg-open contract")
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if canOpenHostFileManager() {
		t.Fatal("headless server must not claim desktop capability")
	}
	if err := openHostFileManager(t.TempDir()); err == nil {
		t.Fatal("headless launch was accepted")
	}

	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(root, "file.ts")
	if err := os.WriteFile(f, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(Record{ID: "headless-4646", SourceFiles: []Part{{Path: f}}}); err != nil {
		t.Fatal(err)
	}
	api := &API{store: store}
	req := httptest.NewRequest(http.MethodPost, "/api/recordings/headless-4646/reveal", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.recordingAction(w, req, "headless-4646", "reveal")
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatal("a failed open must not return success")
	}

	// A launcher that starts but fails must report that failure, not just
	// whether cmd.Start succeeded. No actual GUI is launched in this test.
	bin := t.TempDir()
	opener := filepath.Join(bin, "xdg-open")
	if err := os.WriteFile(opener, []byte("#!/bin/sh\nexit 17\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAY", ":77")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if !canOpenHostFileManager() {
		t.Fatal("test desktop capability missing")
	}
	if err := openHostFileManager(root); err == nil {
		t.Fatal("failed xdg-open was accepted")
	}
}
