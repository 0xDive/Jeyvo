package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func TestRecordDiagnosticZIPUsesOnlySelectedRecordingAndRedacts(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"wanted", "other"} {
		if err := st.addRecord(Record{ID: id, Name: id, Reason: "https://example.invalid/secret?token=VISIBLE_SECRET", Status: "incomplete"}); err != nil {
			t.Fatal(err)
		}
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	if _, err = m.queue.Enqueue(jobs.Job{ID: "wanted_task", Kind: jobs.Verify, RecordID: "wanted", Body: `{"mode":"full","secret":"NEVER_EXPORT"}`}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.queue.Enqueue(jobs.Job{ID: "other_task", Kind: jobs.Verify, RecordID: "other"}); err != nil {
		t.Fatal(err)
	}
	m.logJobDiagnostic("warning", "ffmpeg", "wanted", "wanted_task", "output", "ffmpeg error at https://cdn.test/video?token=VISIBLE_SECRET")
	m.logJobDiagnostic("warning", "ffmpeg", "other", "other_task", "output", "other secret context")
	server := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer server.Close()
	resp, err := server.Client().Get(server.URL + "/api/monitor/record-report?record_id=wanted")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "zip") {
		t.Fatalf("bad diagnostic response: %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	collected := ""
	files := map[string]bool{}
	for _, f := range zr.File {
		files[f.Name] = true
		item, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(item)
		item.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(data) {
			t.Fatal("invalid JSON report", f.Name)
		}
		collected += string(data)
	}
	if len(zr.File) != 6 || !files["sources.json"] || !files["passport.json"] || !files["recording.json"] || !files["jobs.json"] || !files["events.json"] || !files["README.json"] || !strings.Contains(collected, "wanted_task") || strings.Contains(collected, "other_task") || strings.Contains(collected, "NEVER_EXPORT") || strings.Contains(collected, "VISIBLE_SECRET") {
		t.Fatalf("wrong or sensitive ZIP content: %q", collected)
	}
	missing, err := server.Client().Get(server.URL + "/api/monitor/record-report?record_id=no-such-record")
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != 404 {
		t.Fatalf("unknown record response: %d", missing.StatusCode)
	}
}
