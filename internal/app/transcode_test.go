package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestTranscodeQueueAPIAndFileConfinement(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	files := createRecording(t, st, root, "vid490", "done", "real.mp4")
	body := `{"encoder":"libx265","qualities":["source","720"],"crf":27,"threads":2}`
	code, result := requestLibrary44(t, srv.URL, http.MethodPost, "/api/recordings/vid490/transcode", body)
	if code != 202 {
		t.Fatalf("queue transcode %d %+v", code, result)
	}
	tasks := mgr.queue.List()
	if len(tasks) != 1 || tasks[0].Kind != jobs.Transcode || tasks[0].RecordID != "vid490" {
		t.Fatalf("not persisted: %+v", tasks)
	}
	if strings.Contains(tasks[0].Body, files[0]) {
		t.Fatal("task accepted absolute path from HTTP")
	}
	if code, _ = requestLibrary44(t, srv.URL, http.MethodPost, "/api/recordings/vid490/transcode", body); code != 409 {
		t.Fatal("accepted duplicate active transcode")
	}
	if code, _ = requestLibrary44(t, srv.URL, http.MethodPost, "/api/recordings/vid490/transcode", `{"encoder":"libx265","qualities":["source"],"crf":27,"threads":500}`); code != 409 {
		t.Fatalf("invalid thread count: %d", code)
	}
	if code, _ = requestLibrary44(t, srv.URL, http.MethodPost, "/api/recordings/vid490/transcode", `{"encoder":"libx264","qualities":["source"],"crf":27,"threads":2}`); code != 409 {
		t.Fatalf("unsupported encoder: %d", code)
	}
	if code, _ = requestLibrary44(t, srv.URL, http.MethodDelete, "/api/recordings/vid490", `{"mode":"disk"}`); code != 409 {
		t.Fatal("deleted source with transcode queued")
	}
	if err := mgr.queue.SetPriority(tasks[0].ID, 5); err != nil {
		t.Fatal(err)
	}
	if err := mgr.cancelJob(tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ = requestLibrary44(t, srv.URL, http.MethodDelete, "/api/recordings/vid490", `{"mode":"history"}`); code != 200 {
		t.Fatal("could not delete after cancellation")
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatal("transcoding cancellation deleted source")
	}
}
func TestTranscodeVariantEndpointNeverServesUntrackedFiles(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	files := createRecording(t, st, root, "variant490", "done", "recording.mp4")
	q := transcodeRequest{Encoder: "libx265", Qualities: []string{"720"}, CRF: 27, Threads: 2}
	if err := (&API{store: st, manager: mgr}).queueTranscode("variant490", q); err != nil {
		t.Fatal(err)
	}
	dir := transcodeDir(files[0], q)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "720.mp4"), []byte("SECRET VARIANT"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(srv.URL + "/api/recordings/variant490/variants/720")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("served file absent from manifest")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"schema":1,"source":"`+files[0]+`","encoder":"libx265","crf":27,"variants":{"720":{"file":"../../outside.mp4","bytes":14}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	res, err = http.Get(srv.URL + "/api/recordings/variant490/variants/720")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("served poisoned manifest path")
	}
	if code, data := requestLibrary44(t, srv.URL, "GET", "/api/recordings/variant490/variants", ""); code != 200 || data["encoder"] != nil {
		t.Fatalf("list endpoint %d %v", code, data)
	}
	if err := mgr.queue.Cancel(mgr.queue.List()[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := requestLibrary44(t, srv.URL, http.MethodPost, "/api/recordings/variant490/transcode", `{"encoder":"libx265","qualities":["720"],"crf":27,"threads":2}`); code != 202 {
		t.Fatalf("failed to enqueue after cancellation: %d", code)
	}
	var m map[string]any
	json.Unmarshal([]byte(mgr.queue.List()[0].Body), &m)
	if _, ok := m["input"]; ok {
		t.Fatal("untrusted file paths in queue body")
	}
}
