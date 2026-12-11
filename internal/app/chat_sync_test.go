package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatSyncPersistRestoreAndValidation(t *testing.T) {
	root := t.TempDir()
	rec := Record{ID: "sync428", OutputStem: filepath.Join(root, "vod")}
	before, err := readChatSync(rec)
	if err != nil || before.OffsetSeconds != 0 || before.Version != 1 {
		t.Fatalf("default sync: %+v %v", before, err)
	}
	saved, err := writeChatSync(rec, -43)
	if err != nil || saved.OffsetSeconds != -43 {
		t.Fatalf("save: %+v %v", saved, err)
	}
	loaded, err := readChatSync(rec)
	if err != nil || loaded != saved {
		t.Fatalf("load: %+v %v", loaded, err)
	}
	if _, err := writeChatSync(rec, 21601); err == nil {
		t.Fatal("accepted excessive offset")
	}
	if loaded, err := readChatSync(rec); err != nil || loaded.OffsetSeconds != -43 {
		t.Fatalf("invalid write overwrote valid offset: %+v %v", loaded, err)
	}
	// Full backups, the recycle bin and permanent deletion share this list.
	found := false
	for _, path := range recordSidecars(rec) {
		if path == chatSyncPath(rec) {
			found = true
		}
	}
	if !found {
		t.Fatal("sync sidecar was omitted from recording sidecars")
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"version":1,"offset_seconds":77}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(chatSyncPath(rec)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, chatSyncPath(rec)); err == nil {
		if _, err := readChatSync(rec); err == nil {
			t.Fatal("read followed symlink")
		}
		if _, err := writeChatSync(rec, 7); err == nil {
			t.Fatal("write followed symlink")
		}
		raw, _ := os.ReadFile(outside)
		if !strings.Contains(string(raw), `"offset_seconds":77`) {
			t.Fatal("external file modified")
		}
	}
	if got := chatSyncPath(Record{OutputStem: "relative"}); got != "" {
		t.Fatalf("relative path accepted: %q", got)
	}
}

func TestChatSyncAPIAndTrash(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	createRecording(t, st, root, "sync428", "done", "record.mp4")
	rec := st.read().Recordings[0]
	rec.OutputStem = filepath.Join(root, "vod")
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	path := "/api/recordings/sync428/chat/sync"
	code, body := requestLibrary44(t, srv.URL, "GET", path, "")
	if code != 200 || body["offset_seconds"] != float64(0) {
		t.Fatalf("get default: %d %+v", code, body)
	}
	for _, bad := range []string{
		`{}`, `{"bad_field":1}`, `{"offset_seconds":0.1}`, `{"offset_seconds":21601}`,
		`{"offset_seconds":-21601}`, `{"offset_seconds":"120"}`, `{"offset_seconds":null}`,
	} {
		status, _ := requestLibrary44(t, srv.URL, "POST", path, bad)
		if status != 400 {
			t.Errorf("accepted invalid payload %s: %d", bad, status)
		}
	}
	code, body = requestLibrary44(t, srv.URL, "POST", path, `{"offset_seconds":138}`)
	if code != 200 || body["offset_seconds"] != float64(138) {
		t.Fatalf("post: %d %+v", code, body)
	}
	code, body = requestLibrary44(t, srv.URL, "GET", path, "")
	if code != 200 || body["offset_seconds"] != float64(138) {
		t.Fatalf("reload: %d %+v", code, body)
	}
	raw, err := os.ReadFile(chatSyncPath(rec))
	if err != nil {
		t.Fatal(err)
	}
	var stored ChatSync
	if err = json.Unmarshal(raw, &stored); err != nil || stored.OffsetSeconds != 138 {
		t.Fatalf("sidecar: %+v %v", stored, err)
	}
	code, _ = requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/sync428", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatalf("trash rejected: %d", code)
	}
	if _, err := os.Stat(chatSyncPath(rec)); !os.IsNotExist(err) {
		t.Fatalf("not moved into trash: %v", err)
	}
	code, _ = requestLibrary44(t, srv.URL, "POST", "/api/trash/sync428/restore", `{}`)
	if code != 200 {
		t.Fatalf("restore rejected: %d", code)
	}
	stored, err = readChatSync(rec)
	if err != nil || stored.OffsetSeconds != 138 {
		t.Fatalf("not restored: %+v %v", stored, err)
	}
}
