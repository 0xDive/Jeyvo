package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMarkersChatAndTrashByRecordingID(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "annotated", "done", "one.mp4")
	state := st.read()
	rec := state.Recordings[0]
	rec.OutputStem = filepath.Join(root, "stream")
	rec.StartedAt = time.Now().Add(-time.Hour)
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	if err := os.WriteFile(rec.ChatFile, []byte(`{"id":"1","user":"Viewer","text":"Hello","at_seconds":3}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	code, payload := requestLibrary44(t, srv.URL, "POST", "/api/recordings/annotated/markers", `{"label":"fight","at_seconds":12}`)
	if code != 201 {
		t.Fatalf("marker HTTP %d: %+v", code, payload)
	}
	code, payload = requestLibrary44(t, srv.URL, "GET", "/api/recordings/annotated/markers", "")
	if code != 200 || len(payload["markers"].([]any)) != 1 {
		t.Fatalf("get markers HTTP %d: %+v", code, payload)
	}
	code, payload = requestLibrary44(t, srv.URL, "GET", "/api/recordings/annotated/chat", "")
	if code != 200 || len(payload["messages"].([]any)) != 1 {
		t.Fatalf("chat HTTP %d: %+v", code, payload)
	}
	code, payload = requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/annotated", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatalf("trash HTTP %d %+v", code, payload)
	}
	if _, err := os.Stat(rec.ChatFile); !os.IsNotExist(err) {
		t.Fatalf("sidecar not moved: %v", err)
	}
	code, payload = requestLibrary44(t, srv.URL, "POST", "/api/trash/annotated/restore", `{}`)
	if code != 200 {
		t.Fatalf("restore HTTP %d %+v", code, payload)
	}
	if _, err := os.Stat(rec.ChatFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(markerPath(rec)); err != nil {
		t.Fatal(err)
	}
}
