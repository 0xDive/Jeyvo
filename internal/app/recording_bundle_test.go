package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func finishedRemovalJob(t *testing.T, m *Manager, j jobs.Job) {
	t.Helper()
	if _, err := m.queue.Enqueue(j); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.queue.ClaimMedia(time.Minute); !ok || err != nil {
		t.Fatal(err)
	}
	if err := m.queue.Retry(j.ID, fmt.Errorf("failed"), 0, 1); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalMissingPrimaryAndGeneratedParts(t *testing.T) {
	st, m, srv, root := deleteFixture(t)
	file := createRecording(t, st, root, "broken", "incomplete", "demo.mp4")[0]
	stem := strings.TrimSuffix(file, ".mp4")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	var files []string
	for i := 1; i <= 110; i++ {
		files = append(files, filepath.Join(stem+" - parts", fmt.Sprintf("часть %02d.mp4", i)))
	}
	files = append(files, filepath.Join(stem+" - sources", "source 12.audio.aac"), stem+".chat.jsonl", stem+".markers.json", stem+".unverified-1.mp4", filepath.Join(workDirFor(stem), "part-0001.ts.part"), filepath.Join(workDirFor(stem), ".recovery", "part-0001.ts.json"))
	for _, p := range files {
		storageTestWrite(t, p, "fixture", 0)
	}
	unrelated := []string{stem + "-other.mp4", filepath.Join(stem+" - parts", "keep.mp4"), filepath.Join(workDirFor(stem), "user.txt")}
	for _, p := range unrelated {
		storageTestWrite(t, p, "keep", 0)
	}
	finishedRemovalJob(t, m, jobs.Job{ID: "old-verify", RecordID: "broken", Kind: jobs.Verify})
	finishedRemovalJob(t, m, jobs.Job{ID: "old-finalize", RecordID: "broken", Kind: jobs.Finalize})
	token := func() string {
		t.Helper()
		code, result := requestLibrary44(t, srv.URL, "GET", "/api/recordings/broken?check_files=1", "")
		plan, ok := result["removal"].(map[string]any)
		if !ok || code != 200 || len(plan["files"].([]any)) != len(files) {
			t.Fatalf("invalid preview %d %v", code, result["delete_error"])
		}
		return plan["token"].(string)
	}
	body := func(key string) string { return fmt.Sprintf(`{"mode":"disk","token":%q}`, key) }
	old := token()
	storageTestWrite(t, files[0], "replacement", 0)
	if code, _ := requestDelete(t, srv, "broken", body(old)); code != 409 {
		t.Fatalf("stale removal %d", code)
	}
	if len(st.read().Recordings) != 1 || len(m.queue.List()) != 2 {
		t.Fatal("stale plan changed history")
	}
	if code, msg := requestDelete(t, srv, "broken", body(token())); code != 200 {
		t.Fatal(code, msg)
	}
	for _, p := range files {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("left behind", p)
		}
	}
	for _, p := range unrelated {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(st.read().Recordings) != 0 || len(m.queue.List()) != 0 {
		t.Fatal("stale history")
	}
	reloaded, err := newStore(filepath.Dir(st.file))
	if err != nil || len(reloaded.read().Recordings) != 0 {
		t.Fatal("resurrection", err)
	}
}

func TestRemovalTrashRestoresAndPurgesParts(t *testing.T) {
	st, m, _, root := deleteFixture(t)
	a := &API{store: st, manager: m}
	path := createRecording(t, st, root, "sample", "done", "demo.mp4")[0]
	part := filepath.Join(strings.TrimSuffix(path, ".mp4")+" - sources", "source 01.ts")
	storageTestWrite(t, part, "part", 0)
	trash := func() {
		state := st.read()
		plan, err := a.recordRemoval(state, state.Recordings[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.deleteRecording("sample", "trash", plan.Token); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			t.Fatal("part not moved")
		}
	}
	trash()
	if err := a.restoreTrash("sample"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(part); err != nil || string(data) != "part" {
		t.Fatal("restore", err)
	}
	trash()
	if err := a.purgeTrash("sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(part)); !os.IsNotExist(err) {
		t.Fatal("part folder left behind")
	}
}

func TestDetachedRemovalUsesServerFindings(t *testing.T) {
	st, m, srv, root := deleteFixture(t)
	own := createRecording(t, st, root, "kept", "done", "kept.mp4")[0]
	dir := filepath.Join(root, "old - parts")
	for _, name := range []string{"часть 01.mp4", "часть 72.mp4", "other.txt"} {
		storageTestWrite(t, filepath.Join(dir, name), name, 0)
	}
	scan, err := m.scanStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Findings) != 2 || scan.Findings[0].RemovalID == "" || scan.Findings[0].RemovalID != scan.Findings[1].RemovalID {
		t.Fatalf("grouping: %+v", scan.Findings)
	}
	post := func(action, body string, want int) map[string]any {
		t.Helper()
		status, data := requestLibrary44(t, srv.URL, "POST", "/api/storage/removal/"+action, body)
		if status != want {
			t.Fatalf("%s: %d %v", action, status, data)
		}
		return data
	}
	post("preview", `{"path":"../other.mp4"}`, 400)
	post("preview", `{"ids":["../other.mp4"]}`, 409)
	id := scan.Findings[0].RemovalID
	plan := post("preview", fmt.Sprintf(`{"ids":[%q]}`, id), 200)
	body := fmt.Sprintf(`{"ids":[%q],"token":%q}`, id, plan["token"])
	post("execute", body, 200)
	post("execute", body, 409)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "other.txt" {
		t.Fatal("wrong files removed", err)
	}
	if _, err := os.Stat(own); err != nil {
		t.Fatal(err)
	}

	req, _ := json.Marshal(vodImportRequest{URL: "https://www.twitch.tv/videos/2989617750", Root: root, Video: true})
	finishedRemovalJob(t, m, jobs.Job{ID: "import-id", Kind: jobs.ImportVOD, Body: string(req), RecordID: "orphan"})
	source := filepath.Join(root, "Импорт VOD", "twitch", ".jeyvo-vod-import-id.ts")
	storageTestWrite(t, source, "failed import", 0)
	plan = post("preview", `{"job_id":"import-id"}`, 200)
	if len(plan["files"].([]any)) != 1 {
		t.Fatal(plan)
	}
	post("execute", fmt.Sprintf(`{"job_id":"import-id","token":%q}`, plan["token"]), 200)
	if _, err := os.Stat(source); !os.IsNotExist(err) || len(m.queue.List()) != 0 {
		t.Fatal("orphaned VOD was not removed")
	}
}

func TestDismissedMissingFileReappearsAfterChange(t *testing.T) {
	st, m, srv, root := deleteFixture(t)
	p := createRecording(t, st, root, "silent", "done", "silent.mp4")[0]
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := (&API{store: st, manager: m}).queueVerification("silent", "fast"); err == nil || len(m.queue.List()) > 0 {
		t.Fatal("queued absent file")
	}
	if code, res := requestLibrary44(t, srv.URL, "POST", "/api/recovery/dismiss", `{"record_id":"silent","dismiss":true}`); code != 200 {
		t.Fatal(res)
	}
	check := func(scope string, want float64) {
		t.Helper()
		code, res := requestLibrary44(t, srv.URL, "GET", "/api/recovery/records?scope="+scope, "")
		if code != 200 || res["total"] != want {
			t.Fatal(res)
		}
	}
	check("problems", 0)
	check("all", 1)
	storageTestWrite(t, p, "new file", 0)
	check("problems", 1)
}

func TestRemovalProtectsSharedFiles(t *testing.T) {
	st, m, _, root := deleteFixture(t)
	path := createRecording(t, st, root, "first", "done", "shared.mp4")[0]
	if err := st.addRecord(Record{ID: "second", Status: "done", Files: []Part{{Path: path}}}); err != nil {
		t.Fatal(err)
	}
	a := &API{store: st, manager: m}
	if _, err := a.deleteRecording("first", "disk", ""); err == nil {
		t.Fatal("shared file deletion allowed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
