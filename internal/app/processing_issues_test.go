package app

import (
	"context"
	"encoding/json"
	"errors"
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

func TestProcessingErrorsCanBeResolvedButStillAudited(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"r1", "r2"} {
		if err := st.addRecord(Record{ID: name, Name: name, Status: "incomplete", Verification: mediaverify.Result{Status: "failed"}}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	for _, j := range []jobs.Job{
		{ID: "a1", RecordID: "r1", Kind: jobs.Verify}, {ID: "a2", RecordID: "r1", Kind: jobs.Verify},
		{ID: "b1", RecordID: "r2", Kind: jobs.Verify},
	} {
		if _, err := m.queue.Enqueue(j); err != nil {
			t.Fatal(err)
		}
		claim, ok, err := m.queue.Claim(jobs.Verify, time.Minute)
		if !ok || err != nil {
			t.Fatalf("claim %s: %v", j.ID, err)
		}
		if err := m.queue.Retry(claim.ID, errors.New("timestamps invalid"), 0, claim.Attempts); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer server.Close()
	fetch := func(path string) map[string]any {
		t.Helper()
		resp, err := server.Client().Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", path, resp.StatusCode)
		}
		var data map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	expectCount := func(n int) {
		t.Helper()
		for _, route := range []string{"/api/jobs/page?view=failed&group=operation", "/api/jobs"} {
			payload := fetch(route)
			c := payload["counts"].(map[string]any)["failed"].(float64)
			if c != float64(n) {
				t.Fatalf("%s count=%v want=%d", route, c, n)
			}
		}
		stats := m.metrics.Snapshot(m)
		count := stats["jobs"].(map[string]int)["failed"]
		if count != n {
			t.Fatalf("system count=%d want=%d", count, n)
		}
	}
	expectCount(3)
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/jobs/resolve", strings.NewReader(`{"record_id":"r1"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("resolution request failed: %d", resp.StatusCode)
	}
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result["resolved"] != float64(2) {
		t.Fatalf("wrong resolved count: %v", result)
	}
	expectCount(1)
	page := fetch("/api/jobs/page?view=history&group=operation&record_id=r1")
	if page["total"] != float64(2) {
		t.Fatalf("resolved tasks disappeared from history: %v", page)
	}
	for _, raw := range page["items"].([]any) {
		row := raw.(map[string]any)
		if row["state"] != "resolved" || row["last_error"] == "" {
			t.Fatalf("error audit lost: %+v", row)
		}
	}
	// A new failed attempt must show again despite the acknowledged older jobs.
	if _, err := m.queue.Enqueue(jobs.Job{ID: "new1", RecordID: "r1", Kind: jobs.Verify}); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := m.queue.Claim(jobs.Verify, time.Minute)
	if !ok || err != nil {
		t.Fatal(err)
	}
	if err := m.queue.Retry(claimed.ID, errors.New("new error"), 0, claimed.Attempts); err != nil {
		t.Fatal(err)
	}
	expectCount(2)
}

func TestSuccessfulVerifiedRepairClearsOldFailuresNotNewFailures(t *testing.T) {
	before := time.Now().UTC()
	failed := jobs.Job{ID: "old", Kind: jobs.Verify, RecordID: "rec", State: jobs.Failed, UpdatedAt: before, LastError: "PTS invalid"}
	records := map[string]Record{"rec": {ID: "rec", Verification: mediaverify.Result{Status: "verified", CheckedAt: before.Add(time.Minute)}}}
	if openProcessingFailure(failed, records) {
		t.Fatal("historical verification remained active after repair")
	}
	failed.Kind = jobs.Transcode
	if !openProcessingFailure(failed, records) {
		t.Fatal("unrelated transcode error was dismissed")
	}
	failed.Kind = jobs.Verify
	failed.UpdatedAt = before.Add(2 * time.Minute)
	if !openProcessingFailure(failed, records) {
		t.Fatal("new failure after repair should still show")
	}
	records["rec"] = Record{ID: "rec", Verification: mediaverify.Result{Status: "failed", CheckedAt: before.Add(3 * time.Minute)}}
	failed.UpdatedAt = before
	if !openProcessingFailure(failed, records) {
		t.Fatal("failed verification is not evidence of repair")
	}
}

func TestProcessingDeleteOrphanOnly(t *testing.T) {
	st, m, server, root := deleteFixture(t)
	files := createRecording(t, st, root, "indexed", "done", "offline.mp4")
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	remove := func(id string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodDelete, server.URL+"/api/jobs/"+id, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: status %d, want %d", id, resp.StatusCode, want)
		}
	}
	for _, job := range []jobs.Job{
		{ID: "vod", Kind: jobs.ImportVOD, RecordID: "absent"},
		{ID: "keep", Kind: jobs.Verify, RecordID: "indexed"},
		{ID: "other", Kind: jobs.Verify, RecordID: "absent"},
	} {
		if _, err := m.queue.Enqueue(job); err != nil {
			t.Fatal(err)
		}
		remove(job.ID, 409)
		claimed, ok, err := m.queue.ClaimMedia(time.Minute)
		if err != nil || !ok {
			t.Fatalf("claim: %v", err)
		}
		remove(job.ID, 409)
		if err := m.queue.Retry(claimed.ID, errors.New("failed"), 0, claimed.Attempts); err != nil {
			t.Fatal(err)
		}
	}
	remove("keep", 409)
	remove("vod", 200)
	remove("vod", 404)
	if _, err := m.queue.Get("vod"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted job still in memory")
	}
	reopened, err := jobs.Open(filepath.Dir(st.file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Get("vod"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("job returned after restart")
	}
	for _, id := range []string{"keep", "other"} {
		if _, err := reopened.Get(id); err != nil {
			t.Fatal(err)
		}
	}
}
