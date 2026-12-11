package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecoveryWorkbenchPreviewDoesNotMutateSources(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	paths := createRecording(t, st, root, "frag", "incomplete", "part-0001.ts")
	if code, data := requestLibrary44(t, srv.URL, "GET", "/api/recovery/records?scope=problems", ""); code != 200 || data["total"] != float64(1) {
		t.Fatalf("list: %d %#v", code, data)
	}
	record := st.read().Recordings[0]
	c := recoveryCandidate(record, st.read().Settings, false)
	if c.State != "ready" || !c.CanRepair || len(c.Parts) != 1 || c.Parts[0].State != "present" {
		t.Fatalf("candidate: %+v", c)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recovery/queue", `{"record_id":"frag","encoder":"copy","confirm":false}`); code != 400 {
		t.Fatalf("missing confirmation accepted: %d", code)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recovery/queue", `{"record_id":"frag","encoder":"libx264","confirm":true}`); code != 400 {
		t.Fatalf("unsafe automatic transcode accepted: %d", code)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != "sample video" {
		t.Fatal("preview modified source")
	}
	if code, data := requestLibrary44(t, srv.URL, "POST", "/api/recovery/queue", `{"record_id":"frag","encoder":"copy","confirm":true}`); code != 202 {
		t.Fatalf("enqueue: %d %#v", code, data)
	}
	if len(mgr.queue.List()) != 1 {
		t.Fatalf("repair not queued: %+v", mgr.queue.List())
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recovery/queue", `{"record_id":"frag","encoder":"copy","confirm":true}`); code != 409 {
		t.Fatalf("duplicate recovery scheduled: %d", code)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != "sample video" {
		t.Fatal("queue touched source")
	}
}

func TestRecoveryWorkbenchRejectsUnsafeAndUnsealedParts(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".jeyvo", "part-0001.ts.part")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("committed"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := defaultSettings(root)
	settings.RecordingsDir = root
	rec := Record{ID: "unfinished", Status: "incomplete", Files: []Part{{Path: path}}}
	got := recoveryCandidate(rec, settings, false)
	if got.CanRepair || got.Parts[0].State != "checkpoint_bad" {
		t.Fatalf("unverified .part offered for repair: %+v", got)
	}
	outside := filepath.Join(t.TempDir(), "part-0001.ts")
	_ = os.WriteFile(outside, []byte("out"), 0600)
	rec.Files = []Part{{Path: outside}}
	if got = recoveryCandidate(rec, settings, false); got.CanRepair {
		t.Fatal("outside root offered for repair", got)
	}
	evil := filepath.Join(root, "link.ts")
	if err := os.Symlink(outside, evil); err == nil {
		rec.Files = []Part{{Path: evil}}
		if got = recoveryCandidate(rec, settings, false); got.CanRepair {
			t.Fatal("symlink offered for repair", got)
		}
	}
}

func TestPassportNeverInventsLostSeconds(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	rec := Record{ID: "passport", Name: "Example", Status: "incomplete", StartedAt: time.Now().Add(-2 * time.Minute), OutputStem: filepath.Join(root, "passport"), DurationSeconds: 42, MissingSegments: 2, Reconnects: 3}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	a := &API{store: st, manager: mgr}
	p := a.recordingPassport(rec)
	if p.LostDurationKnown || p.KnownLostSeconds != 0 || p.RecordedSeconds != 42 {
		t.Fatalf("invented loss: %+v", p)
	}
	if code, data := requestLibrary44(t, srv.URL, "GET", "/api/recovery/passport?record_id=passport", ""); code != 200 || data["lost_duration_known"] != false {
		t.Fatalf("passport: %d %+v", code, data)
	}
	if code, _ := requestLibrary44(t, srv.URL, "GET", "/api/recovery/passport?record_id=../../etc", ""); code != 400 {
		t.Fatalf("traversal accepted: %d", code)
	}
	base := rec.StartedAt
	f, e := newCaptureTimelineWriter(rec)
	if e != nil {
		t.Fatal(e)
	}
	first := base.Add(time.Second)
	second := base.Add(15 * time.Second)
	if e = f.recordCommitted(Segment{Sequence: 100, Duration: 2, ProgramDate: first}, 1, 0); e != nil {
		t.Fatal(e)
	}
	if e = f.recordCommitted(Segment{Sequence: 103, Duration: 2, ProgramDate: second}, 1, 2); e != nil {
		t.Fatal(e)
	}
	if e = f.close(); e != nil {
		t.Fatal(e)
	}
	p = a.recordingPassport(rec)
	if !p.LostDurationKnown || p.KnownLostSeconds != 12 || len(p.Gaps) != 1 {
		t.Fatalf("real loss not reported: %+v", p)
	}
	// Diagnostic output must not contain original filesystem paths or signed CDN URLs.
	bytes, e := a.recordReport(rec.ID)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(bytes), root) {
		t.Fatal("leaked filesystem path")
	}
	var verify map[string]any
	_ = json.Unmarshal([]byte(`{"id":"passport"}`), &verify)
}

// A retried button press or two browser tabs must not produce competing
// recovery writers for the same record. This exercises the *HTTP* preflight
// rather than just Queue.Enqueue, which uses intentionally unique job IDs.
func TestConcurrentRecoveryRequestsOnlyQueueOneWriter(t *testing.T) {
	cases := []struct {
		path, body, kind string
		part             bool
	}{
		{"/api/recovery/queue", `{"record_id":"concurrent4640","encoder":"copy","confirm":true}`, "repair", false},
		{"/api/recovery/prepare", `{"record_id":"concurrent4640","confirm":true}`, "prepare_sources", true},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			st, mgr, server, root := deleteFixture(t)
			var input string
			if tc.part {
				input, _ = makeVerifiedPart4640(t, root, "concurrent4640")
			} else {
				input = createRecording(t, st, root, "concurrent4640", "incomplete", "part-0001.ts")[0]
			}
			if tc.part {
				if err := st.addRecord(Record{ID: "concurrent4640", Status: "incomplete", RecordingsRoot: root, Files: []Part{{Path: input}}}); err != nil {
					t.Fatal(err)
				}
			}
			const workers = 10
			start := make(chan struct{})
			codes := make(chan int, workers)
			errors := make(chan error, workers)
			var group sync.WaitGroup
			for i := 0; i < workers; i++ {
				group.Add(1)
				go func() {
					defer group.Done()
					<-start
					request, err := http.NewRequest("POST", server.URL+tc.path, strings.NewReader(tc.body))
					if err != nil {
						errors <- err
						return
					}
					request.Header.Set("Content-Type", "application/json")
					response, err := server.Client().Do(request)
					if err != nil {
						errors <- err
						return
					}
					codes <- response.StatusCode
					response.Body.Close()
				}()
			}
			close(start)
			group.Wait()
			close(codes)
			close(errors)
			for err := range errors {
				t.Fatal(err)
			}
			accepted, denied := 0, 0
			for code := range codes {
				switch code {
				case http.StatusAccepted:
					accepted++
				case http.StatusConflict:
					denied++
				default:
					t.Fatalf("unexpected HTTP status %d", code)
				}
			}
			if accepted != 1 || denied != workers-1 || len(mgr.queue.List()) != 1 {
				t.Fatalf("competing recovery tasks: accepted=%d conflict=%d jobs=%d", accepted, denied, len(mgr.queue.List()))
			}
		})
	}
}
