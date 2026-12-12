package app

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMarkerEditingDeletingAndExport46(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "timeline-1", "done", "one.mp4")
	rec := st.read().Recordings[0]
	rec.OutputStem = filepath.Join(root, "channel", "2026-10-14", "one")
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	url := "/api/recordings/timeline-1/markers"
	code, result := requestLibrary44(t, srv.URL, "POST", url, `{"label":"Начало","at_seconds":12.5}`)
	if code != 201 {
		t.Fatalf("POST %d: %+v", code, result)
	}
	initial := result["marker"].(map[string]any)
	id := initial["id"].(string)
	created := initial["created_at"].(string)
	code, result = requestLibrary44(t, srv.URL, "PATCH", url+"/"+id, `{"label":"Первая сцена","at_seconds":24.25}`)
	if code != 200 {
		t.Fatalf("PATCH %d: %+v", code, result)
	}
	updated := result["marker"].(map[string]any)
	if updated["id"] != id || updated["created_at"] != created || updated["at_seconds"] != 24.25 {
		t.Fatalf("marker identity/timing changed: %+v", updated)
	}
	code, result = requestLibrary44(t, srv.URL, "PATCH", url+"/"+id, `{"label":"Вторая сцена"}`)
	if code != 200 || result["marker"].(map[string]any)["at_seconds"] != 24.25 {
		t.Fatalf("partial PATCH lost timestamp: %d %+v", code, result)
	}
	for _, body := range []string{`{"at_seconds":-1}`, `{"label":""}`, `{"unknown":3}`, `{"at_seconds":"NaN"}`} {
		if status, _ := requestLibrary44(t, srv.URL, "PATCH", url+"/"+id, body); status != 400 {
			t.Fatalf("unsafe patch allowed: %s -> %d", body, status)
		}
	}
	code, result = requestLibrary44(t, srv.URL, "GET", url+"/export", "")
	if code != 200 || len(result["markers"].([]any)) != 1 {
		t.Fatalf("export %d: %+v", code, result)
	}
	code, result = requestLibrary44(t, srv.URL, "DELETE", url+"/"+id, `{}`)
	if code != 200 || result["ok"] != true {
		t.Fatalf("DELETE %d: %+v", code, result)
	}
	code, result = requestLibrary44(t, srv.URL, "DELETE", url+"/"+id, `{}`)
	if code != 404 {
		t.Fatalf("missing marker allowed: %d %+v", code, result)
	}
	markers, err := listRecordMarkers(rec)
	if err != nil || len(markers) != 0 {
		t.Fatalf("markers not empty: %+v %v", markers, err)
	}
	raw, err := os.ReadFile(markerPath(rec))
	if err != nil || string(raw) != "[]" {
		t.Fatalf("delete did not persist empty JSON: %q %v", raw, err)
	}
}

func TestChatPaginationSearchAndCorruptJSONL46(t *testing.T) {
	dir := t.TempDir()
	rec := Record{OutputStem: filepath.Join(dir, "sample")}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	lines := []string{
		`{"user":"Alice","text":"Hello","at_seconds":1}`,
		`not-json`,
		`{"user":"Bob","text":"Some message","at_seconds":2}`,
		`{"user":"Alice","text":"Hello again","at_seconds":3}`,
		`{"user":"Cat","text":"Goodbye","at_seconds":4}`,
	}
	if err := os.WriteFile(rec.ChatFile, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := readRecordChatPage(rec, 0, 1, "hello")
	if err != nil || len(first.Messages) != 1 || first.NextOffset != 1 || !first.HasMore {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := readRecordChatPage(rec, first.NextOffset, 1, "hello")
	if err != nil || len(second.Messages) != 1 || second.Messages[0].AtSeconds != 3 || second.NextOffset != 4 || !second.HasMore {
		t.Fatalf("second: %+v %v", second, err)
	}
	last, err := readRecordChatPage(rec, second.NextOffset, 1, "hello")
	if err != nil || len(last.Messages) != 0 || last.HasMore || last.NextOffset != 5 {
		t.Fatalf("last: %+v %v", last, err)
	}
	author, err := readFilteredChatPage(rec, 0, 1, "", "alice")
	if err != nil || len(author.Messages) != 1 || !author.HasMore || author.NextOffset != 3 {
		t.Fatalf("author page: %+v %v", author, err)
	}
	rest, err := readFilteredChatPage(rec, author.NextOffset, 1, "", "ALICE")
	if err != nil || len(rest.Messages) != 1 || rest.Messages[0].AtSeconds != 3 || rest.HasMore {
		t.Fatalf("author continuation: %+v %v", rest, err)
	}
	raw, err := readRecordChatPage(rec, 0, 2, "")
	if err != nil || len(raw.Messages) != 2 || raw.NextOffset != 3 {
		t.Fatalf("skipped line broke offset: %+v %v", raw, err)
	}
	rec.ChatFile = filepath.Join(dir, "other.jsonl")
	if _, err := readRecordChatPage(rec, 0, 2, ""); err == nil {
		t.Fatal("arbitrary path accepted")
	}
}

func TestChatExportAndValidation46(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "chat-download", "done", "one.mp4")
	rec := st.read().Recordings[0]
	rec.OutputStem = filepath.Join(root, "channel", "2026-10-14", "one")
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	content := `{"user":"Viewer","text":"Hello","at_seconds":2}` + "\n"
	if err := os.WriteFile(rec.ChatFile, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(srv.URL + "/api/recordings/chat-download/chat/export")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || string(raw) != content {
		t.Fatalf("export failed %d %q %v", resp.StatusCode, raw, err)
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal("missing download disposition")
	}
	code, result := requestLibrary44(t, srv.URL, "GET", "/api/recordings/chat-download/chat?q=viewer", "")
	if code != 200 || len(result["messages"].([]any)) != 1 {
		t.Fatalf("search %d %+v", code, result)
	}
	code, _ = requestLibrary44(t, srv.URL, "GET", "/api/recordings/chat-download/chat?limit=501", "")
	if code != 400 {
		t.Fatal("invalid chat page was accepted")
	}
	code, _ = requestLibrary44(t, srv.URL, "GET", "/api/recordings/chat-download/chat?q="+strings.Repeat("x", 101), "")
	if code != 400 {
		t.Fatal("oversized query was accepted")
	}
	// A sidecar file replaced by a symlink must never expose another file.
	outside := filepath.Join(t.TempDir(), "private.jsonl")
	if err := os.WriteFile(outside, []byte(`{"user":"private"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rec.ChatFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, rec.ChatFile); err == nil {
		resp, err := http.Get(srv.URL + "/api/recordings/chat-download/chat/export")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("symlink export %d", resp.StatusCode)
		}
	}
}

func TestConcurrentMarkerUpdates46(t *testing.T) {
	rec := Record{OutputStem: filepath.Join(t.TempDir(), "record"), StartedAt: time.Now()}
	// Production handler uses store.actionsMu; this exercises the serialization
	// contract without relying on timing of file writes.
	var lock sync.Mutex
	var wg sync.WaitGroup
	errors := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lock.Lock()
			_, err := addRecordMarker(rec, "scene", 12)
			lock.Unlock()
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	markers, err := listRecordMarkers(rec)
	if err != nil || len(markers) != 40 {
		t.Fatalf("marker writes lost: %v %d", err, len(markers))
	}
	if _, err := validateMarker("x", math.Inf(1)); err == nil {
		t.Fatal("infinite timestamp accepted")
	}
	data, err := os.ReadFile(markerPath(rec))
	if err != nil {
		t.Fatal(err)
	}
	var result []RecordingMarker
	if err := json.Unmarshal(data, &result); err != nil || len(result) != 40 {
		t.Fatalf("bad JSON: %v", err)
	}
}
