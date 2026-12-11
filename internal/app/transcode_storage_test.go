package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

func TestRenditionsFollowParentToTrashAndRestore(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	files := createRecording(t, st, root, "with-variants", "done", "video.mp4")
	opts := transcodeRequest{Encoder: "libx265", CRF: 27}
	dir := transcodeDir(files[0], opts)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("completed variant")
	path := filepath.Join(dir, "480.mp4")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	manifest := mediaprocess.Manifest{Schema: 1, Fingerprint: "known", Source: files[0], Encoder: opts.Encoder, CRF: opts.CRF, Variants: map[string]mediaprocess.Variant{"480": {File: "480.mp4", Bytes: int64(len(content))}}}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if code, data := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/with-variants", `{"mode":"trash"}`); code != 200 {
		t.Fatalf("trash %d %v", code, data)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rendition not moved to trash: %v", err)
	}
	if code, data := requestLibrary44(t, srv.URL, "POST", "/api/trash/with-variants/restore", `{}`); code != 200 {
		t.Fatalf("restore %d %v", code, data)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(content) {
		t.Fatal("rendition not restored")
	}
	if code, data := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/with-variants", `{"mode":"disk"}`); code != 200 {
		t.Fatalf("permanent delete %d %v", code, data)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rendition survived permanent deletion: %v", err)
	}
}
