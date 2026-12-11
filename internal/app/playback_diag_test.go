package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestBrowserPlaybackIssueEntersDiagnosticsAndQueuesSeekCheck(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	input := filepath.Join(root, "archive", "damaged.mp4")
	if err := os.MkdirAll(filepath.Dir(input), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("fake test media"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "browser-bad", Name: "Browser", Status: "done", Files: []Part{{Path: input, Bytes: 15}}}); err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/recordings/browser-bad/playback-issue"
	if status, _ := requestLibrary44(t, srv.URL, "POST", endpoint, `{"kind":"unknown"}`); status != 400 {
		t.Fatalf("bad reason status %d", status)
	}
	if status, _ := requestLibrary44(t, srv.URL, "POST", "/api/recordings/other/playback-issue", `{"kind":"media_error"}`); status != 404 {
		t.Fatalf("other record status %d", status)
	}
	status, response := requestLibrary44(t, srv.URL, "POST", endpoint, `{"kind":"seek_mismatch"}`)
	if status != 200 {
		t.Fatalf("report status %d %+v", status, response)
	}
	if len(mgr.queue.List()) != 1 || mgr.queue.List()[0].Kind != jobs.Verify {
		t.Fatalf("no queued seek check: %+v", mgr.queue.List())
	}
	journal, err := mgr.diagnostics.List(MonitorEventFilter{RecordID: "browser-bad", Limit: 50})
	if err != nil || len(journal.Events) == 0 {
		t.Fatalf("diagnostic missing: %+v %v", journal, err)
	}
	found := false
	for _, ev := range journal.Events {
		if ev.Code == "browser_playback_issue" && strings.Contains(ev.Message, "seek_mismatch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("report not visible in diagnostics: %+v", journal.Events)
	}
	status, response = requestLibrary44(t, srv.URL, "POST", endpoint, `{"kind":"media_error"}`)
	if status != 200 || response["already_reported"] != true || len(mgr.queue.List()) != 1 {
		t.Fatalf("report rate limit failed: %d %+v", status, response)
	}
}
