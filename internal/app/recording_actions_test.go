package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestMediaPreviewSupportsRangeAndRejectsUnknownID(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "movie.mp4")
	data, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "test-video", Status: "done", Files: []Part{{Path: file, Bytes: int64(len(data))}}}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/recordings/test-video/video", nil)
	req.Header.Set("Range", "bytes=0-127")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || len(out) != 128 || !strings.Contains(res.Header.Get("Content-Type"), "video/mp4") {
		t.Fatalf("range %d bytes %d %v", res.StatusCode, len(out), res.Header)
	}
	res, err = http.Get(srv.URL + "/api/recordings/unknown/video")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("unknown record disclosed file")
	}
}
