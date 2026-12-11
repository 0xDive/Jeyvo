package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestPlayerTimelineSeparateFromLongerChat(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("needs FFprobe")
	}
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile("testdata/legacy_mp4.mp4")
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(dir, "stream")
	path := stem + ".mp4"
	if err := os.WriteFile(path, sample, 0600); err != nil {
		t.Fatal(err)
	}
	chatPath := stem + ".chat.jsonl"
	if err := os.WriteFile(chatPath, []byte(strings.Join([]string{
		`{"user":"Viewer","at_seconds":2,"text":"start"}`,
		`{"user":"Viewer","at_seconds":8100,"text":"later than file"}`,
	}, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "record1", Status: "done", OutputStem: stem, ChatFile: chatPath, DurationSeconds: 8168, Files: []Part{{Path: path, Bytes: int64(len(sample))}}}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), st, http.DefaultClient)
	server := httptest.NewServer(newHandler(st, manager, http.DefaultClient, webui.Static()))
	defer server.Close()
	read := func(route string) (int, []byte) {
		t.Helper()
		response, err := http.Get(server.URL + route)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, body
	}
	status, body := read("/api/recordings/record1/playback-info")
	if status != 200 {
		t.Fatalf("metadata status: %d %s", status, body)
	}
	var got playbackInfo
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.CapturedSeconds != 8168 || got.MetadataSeconds < 2 || got.MetadataSeconds > 3 || !got.MetadataAvailable || got.FileBytes != int64(len(sample)) {
		t.Fatalf("playback info must describe real short media independently of captured duration: %+v", got)
	}
	status, body = read("/api/recordings/record1/chat/summary")
	if status != 200 {
		t.Fatalf("chat summary status: %d %s", status, body)
	}
	var summary ChatReplaySummary
	if err := json.Unmarshal(body, &summary); err != nil {
		t.Fatal(err)
	}
	if !summary.Available || summary.LastMessageSeconds != 8100 || summary.DurationSeconds != 8168 || summary.TotalMessages != 2 {
		t.Fatalf("chat metadata mixed with video: %+v", summary)
	}
	status, _ = read("/api/recordings/other/playback-info")
	if status != 404 {
		t.Fatalf("unknown id must not expose paths; status %d", status)
	}
}
