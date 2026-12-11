package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPerChannelRootCanTrashAndRestoreRecording(t *testing.T) {
	st, _, srv, globalRoot := deleteFixture(t)
	otherRoot := filepath.Join(filepath.Dir(globalRoot), "other_channel_root")
	if err := os.MkdirAll(otherRoot, 0700); err != nil {
		t.Fatal(err)
	}
	path := createRecording(t, st, otherRoot, "per-channel", "done", "one.mp4")[0]
	rec := st.read().Recordings[0]
	rec.RecordingsRoot = otherRoot
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	code, resp := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/per-channel", `{"mode":"trash"}`)
	if code != 200 {
		t.Fatalf("trash with own root status=%d response=%v", code, resp)
	}
	code, resp = requestLibrary44(t, srv.URL, "POST", "/api/trash/per-channel/restore", `{}`)
	if code != 200 {
		t.Fatalf("restore status=%d response=%v", code, resp)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
