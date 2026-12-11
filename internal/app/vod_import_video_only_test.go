package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/webui"
)

const testVODURL441 = "https://www.twitch.tv/videos/2989617750"

func testVODCleanupSetup(t *testing.T) (*Store, *Manager, *httptest.Server, jobs.Job, Record, string, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), store, http.DefaultClient)
	job := jobs.Job{ID: "abc441", Kind: jobs.ImportVOD, RecordID: "vod_abc441", Body: `{"url":"https://www.twitch.tv/videos/2989617750","video":true,"chat":true}`}
	if _, err = mgr.queue.Enqueue(job); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := mgr.queue.ClaimMedia(time.Minute)
	if err != nil || !ok {
		t.Fatalf("job claim %v %v", err, ok)
	}
	if err = mgr.queue.Complete(claimed.ID); err != nil {
		t.Fatal(err)
	}
	job, err = mgr.queue.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "records")
	folder := filepath.Join(root, "Импорт VOD", "twitch")
	if err = os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(folder, ".jeyvo-vod-"+job.ID+".ts")
	mp4 := filepath.Join(folder, "twitch-2989617750-"+job.ID+".mp4")
	if err = os.WriteFile(source, []byte("test original stream"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(mp4, []byte("test mp4 output"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{
		ID: job.RecordID, RecordingsRoot: root, Status: "done", Platform: "twitch",
		ImportSourceURL: testVODURL441, ImportVODID: "2989617750", ImportChatStatus: "failed", ImportChatError: "Twitch page 2",
		Files:        []Part{{Path: mp4, Bytes: int64(len("test mp4 output")), Duration: 120}},
		SourceFiles:  []Part{{Path: source, Bytes: int64(len("test original stream")), Duration: 120}},
		Verification: mediaverify.Result{Status: "verified", CheckedAt: time.Now().Add(time.Second), DurationSeconds: 120, Warning: "FFprobe и 5 контрольные перемотки пройдены"},
	}
	if err = store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newHandler(store, mgr, http.DefaultClient, webui.Static()))
	t.Cleanup(srv.Close)
	return store, mgr, srv, job, rec, source, mp4
}

func TestVODImportDisablesChatForNewAndOldJobs(t *testing.T) {
	updated, _, err := validateVODRequest(vodImportRequest{URL: testVODURL441, Video: true, Chat: true})
	if err != nil || updated.Chat {
		t.Fatalf("video+chat should become video-only: %+v %v", updated, err)
	}
	if _, _, err = validateVODRequest(vodImportRequest{URL: testVODURL441, Video: false, Chat: true}); err == nil {
		t.Fatal("chat-only still accepted")
	}
	store, mgr, srv, job, _, src, mp4 := testVODCleanupSetup(t)
	if err = mgr.runVODImport(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	rec, _ := findRecordByID(store.read().Recordings, job.RecordID)
	if rec.ImportChatStatus != "not_requested" || rec.ImportChatError != "" {
		t.Fatalf("failed old chat state not cleared: %+v", rec)
	}
	for _, p := range []string{src, mp4} {
		if _, err = os.Stat(p); err != nil {
			t.Fatalf("file altered: %v", err)
		}
	}
	status, _ := requestLibrary44(t, srv.URL, "POST", "/api/vod-imports", `{"url":"https://www.twitch.tv/videos/2989617750","chat":true}`)
	if status != 400 {
		t.Fatalf("chat-only API request status=%d", status)
	}
	status, response := requestLibrary44(t, srv.URL, "GET", "/api/vod-imports/capabilities", "")
	if status != 200 || response["twitch_chat"] != false {
		t.Fatalf("chat still advertised: %v %v", status, response)
	}
}

func TestVODSourceNeedsFullVerifyAndExplicitConsent(t *testing.T) {
	store, _, srv, job, rec, source, mp4 := testVODCleanupSetup(t)
	endpoint := "/api/vod-imports/" + job.ID + "/cleanup-source"
	for _, tc := range []struct {
		payload string
		code    int
	}{{`{}`, 400}, {`{"confirm":true}`, 409}} {
		status, _ := requestLibrary44(t, srv.URL, "POST", endpoint, tc.payload)
		if status != tc.code {
			t.Fatalf("unexpected status %v for %v", status, tc.payload)
		}
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("original removed prematurely")
	}
	rec.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена"
	rec.Verification.CheckedAt = time.Now().Add(time.Second)
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	status, result := requestLibrary44(t, srv.URL, "POST", endpoint, `{"confirm":true}`)
	if status != 200 || result["removed_bytes"] != float64(len("test original stream")) {
		t.Fatalf("cleanup result: %d %+v", status, result)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source still there: %v", err)
	}
	if _, err := os.Stat(mp4); err != nil {
		t.Fatalf("MP4 deleted: %v", err)
	}
	final, _ := findRecordByID(store.read().Recordings, rec.ID)
	if len(final.SourceFiles) != 0 || len(final.Files) != 1 {
		t.Fatalf("bad updated record %+v", final)
	}
	// Double cleanup must not delete anything else.
	if code, _ := requestLibrary44(t, srv.URL, "POST", endpoint, `{"confirm":true}`); code != 409 {
		t.Fatalf("repeat %d", code)
	}
}

func TestVODSourceBlocksTruncationAndTampering(t *testing.T) {
	store, mgr, _, job, rec, source, mp4 := testVODCleanupSetup(t)
	rec.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена"
	rec.Verification.CheckedAt = time.Now().Add(time.Second)
	rec.SourceFiles[0].Duration = 240
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.cleanupVODSource(job); err == nil || !strings.Contains(err.Error(), "Длительность") {
		t.Fatalf("truncated file allowed: %v", err)
	}
	rec.SourceFiles[0].Duration = 120
	rec.SourceFiles[0].Path = filepath.Join(t.TempDir(), "outside.ts")
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.cleanupVODSource(job); err == nil {
		t.Fatal("foreign source allowed")
	}
	rec.SourceFiles[0].Path = source
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp4, []byte("modified but equal"), 0600); err != nil {
		t.Fatal(err)
	}
	rec.Verification.CheckedAt = time.Now().Add(-time.Hour)
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.cleanupVODSource(job); err == nil {
		t.Fatal("modified MP4 accepted")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source destroyed: %v", err)
	}
}

func TestVODSourceFailsIfQueuedOperation(t *testing.T) {
	_, mgr, _, job, _, src, _ := testVODCleanupSetup(t)
	_, err := mgr.queue.Enqueue(jobs.Job{ID: "pendingVerify", Kind: jobs.Verify, RecordID: job.RecordID, Body: `{"mode":"full"}`})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.cleanupVODSource(job)
	if err == nil || !strings.Contains(err.Error(), "задач") {
		t.Fatalf("operation not protected: %v", err)
	}
	if _, err = os.Stat(src); err != nil {
		t.Fatal(err)
	}
}

func TestVODImportCapabilitiesAndSourcesInAPI(t *testing.T) {
	store, _, srv, _, rec, _, _ := testVODCleanupSetup(t)
	status, body := requestLibrary44(t, srv.URL, "GET", "/api/vod-imports", "")
	if status != 200 {
		t.Fatal(status)
	}
	rows := body["imports"].([]any)
	if len(rows) != 1 {
		t.Fatalf("rows=%d", len(rows))
	}
	row := rows[0].(map[string]any)
	src := row["source"].(map[string]any)
	if src["present"] != true || src["allowed"] != false {
		t.Fatalf("expected full verification before deletion: %+v", src)
	}
	// Legacy request body still exposes the video job, not chat as supported.
	if _, ok := row["chat"]; ok {
		t.Fatalf("legacy chat advertised: %+v", row)
	}
	rec.ImportChatStatus = "not_requested"
	rec.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена"
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	status, body = requestLibrary44(t, srv.URL, "GET", "/api/vod-imports", "")
	if status != 200 {
		t.Fatal(status)
	}
	src = body["imports"].([]any)[0].(map[string]any)["source"].(map[string]any)
	if src["allowed"] != true {
		t.Fatalf("approved source not exposed: %+v", src)
	}
}

// No external network is needed to re-open the job's saved request.
func TestVODImportLegacyRequestJson(t *testing.T) {
	var request vodImportRequest
	if err := json.Unmarshal([]byte(`{"url":"https://www.twitch.tv/videos/2989617750","video":true,"chat":true}`), &request); err != nil {
		t.Fatal(err)
	}
	updated, _, err := validateVODRequest(request)
	if err != nil || updated.Chat {
		t.Fatalf("old job can't complete video-only: %v %+v", err, updated)
	}
}

func TestVODSourceNeverRemovesSharedSource(t *testing.T) {
	store, mgr, _, job, rec, source, _ := testVODCleanupSetup(t)
	rec.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена"
	if err := store.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(Record{ID: "another", Status: "done", Files: []Part{{Path: source}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.cleanupVODSource(job); err == nil || !strings.Contains(err.Error(), "ещё одной") {
		t.Fatalf("shared VOD source was not protected: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("shared source was deleted: %v", err)
	}
}
