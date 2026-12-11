package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func TestProcessingPagePaginatesAfterGrouping(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 42; i++ {
		id := "rec_" + strconv.Itoa(i)
		if err := st.addRecord(Record{ID: id, Name: "Канал " + strconv.Itoa(i), Title: "Эфир", Status: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	for i := 0; i < 84; i++ {
		id := "testjob_" + strconv.Itoa(i)
		rid := "rec_" + strconv.Itoa(i/2)
		if _, err := m.queue.Enqueue(jobs.Job{ID: id, Kind: jobs.Finalize, RecordID: rid, Body: `{}`}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 84; i++ {
		job, ok, err := m.queue.ClaimMedia(time.Minute)
		if err != nil || !ok {
			t.Fatalf("claim %d: %v", i, err)
		}
		if err := m.queue.Complete(job.ID); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	fetch := func(path string) (int, map[string]any) {
		t.Helper()
		res, e := srv.Client().Get(srv.URL + path)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var body map[string]any
		if e = json.NewDecoder(res.Body).Decode(&body); e != nil {
			t.Fatal(e)
		}
		return res.StatusCode, body
	}
	code, page := fetch("/api/jobs/page?view=history&group=record&limit=20&offset=0")
	if code != 200 || page["total"] != float64(42) || len(page["items"].([]any)) != 20 {
		t.Fatalf("bad record grouping: %v", page)
	}
	code, page = fetch("/api/jobs/page?view=history&group=record&limit=20&offset=40")
	if code != 200 || len(page["items"].([]any)) != 2 {
		t.Fatal("last page incorrect", page)
	}
	code, page = fetch("/api/jobs/page?view=history&group=operation&record_id=rec_3&limit=8")
	if code != 200 || page["total"] != float64(2) {
		t.Fatal("record's operations not linked", page)
	}
	for _, raw := range page["items"].([]any) {
		row := raw.(map[string]any)
		if row["record_id"] != "rec_3" || row["record_exists"] != true {
			t.Fatal("wrong recording linked", row)
		}
		if _, private := row["body"]; private {
			t.Fatal("private job body leaked")
		}
	}
	code, page = fetch("/api/jobs/page?view=history&group=record&q=%D0%9A%D0%B0%D0%BD%D0%B0%D0%BB%2030")
	if code != 200 || page["total"] != float64(1) {
		t.Fatal("server-side search does not work", page)
	}
	for _, path := range []string{"/api/jobs/page?limit=500", "/api/jobs/page?view=unknown", "/api/jobs/page?offset=-1", "/api/jobs/page?q=" + strings.Repeat("x", 180)} {
		status, _ := fetch(path)
		if status != 400 {
			t.Fatal("missing pagination validation", path, status)
		}
	}
}

func TestJobJournalFiltersByExactOperationAndRecord(t *testing.T) {
	st, e := newStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	m.logJobDiagnostic("warning", "processing", "record_a", "job_a", "test_failed", "PTS mismatch: token=SECRET")
	m.logJobDiagnostic("info", "processing", "record_a", "job_b", "test_done", "finished")
	m.logJobDiagnostic("info", "processing", "record_b", "job_c", "test_done", "finished")
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	for _, tc := range []struct {
		path  string
		total int
		job   string
	}{
		{"/api/monitor/events?job_id=job_a&limit=20", 1, "job_a"},
		{"/api/monitor/events?record_id=record_a&limit=20", 2, ""},
		{"/api/monitor/events?job_id=unknown&limit=20", 0, ""},
	} {
		res, e := srv.Client().Get(srv.URL + tc.path)
		if e != nil {
			t.Fatal(e)
		}
		var page MonitorEventPage
		e = json.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if e != nil {
			t.Fatal(e)
		}
		if res.StatusCode != 200 || page.Total != tc.total {
			t.Fatalf("%s: %+v", tc.path, page)
		}
		if tc.job != "" && (len(page.Events) != 1 || page.Events[0].JobID != tc.job || strings.Contains(page.Events[0].Message, "SECRET")) {
			t.Fatalf("wrong/sensitive job log: %+v", page)
		}
	}
}
