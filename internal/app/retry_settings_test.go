package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

// The user may switch to NVENC after the initial stream-copy merge failed.
// Retrying must use the CURRENT settings instead of replaying an immutable
// job containing the old "copy" mode, and must clear previous remux errors.
func TestManualRetryUsesNewVideoSettings(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "switch_profiles", Status: "incomplete", Name: "channel", RemuxErrors: []string{"old h264 profile mismatch"}}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{})
	defer func() { cancel(); m.wait() }()
	_, err = m.queue.Enqueue(jobs.Job{ID: finalizeID(rec.ID), Kind: jobs.Finalize, RecordID: rec.ID,
		Body: `{"output_container":"mp4","video_mode":"copy","gpu_backend":"auto"}`, EndState: "done"})
	if err != nil {
		t.Fatal(err)
	}
	// A user retry is available only after failure, not while the job is
	// already pending in the dispatcher.
	_, claimed, claimErr := m.queue.Claim(jobs.Finalize, time.Minute)
	if claimErr != nil || !claimed {
		t.Fatalf("failed to claim original task: %v", claimErr)
	}
	if err = m.queue.Retry(finalizeID(rec.ID), context.DeadlineExceeded, 0, 1); err != nil {
		t.Fatal(err)
	}
	_, err = st.patchSettings(map[string]json.RawMessage{"video_mode": []byte(`"h264"`), "gpu_backend": []byte(`"nvenc"`)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newHandler(st, m, m.client, webui.Static()))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/jobs/"+finalizeID(rec.ID)+"/retry", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry HTTP %d", resp.StatusCode)
	}
	job, err := jobs.Open(st.file[:len(st.file)-len("state.json")])
	if err != nil {
		t.Fatal(err)
	}
	j, err := job.Get(finalizeID(rec.ID))
	if err != nil {
		t.Fatal(err)
	}
	var config processingSettings
	if err = json.Unmarshal([]byte(j.Body), &config); err != nil {
		t.Fatal(err)
	}
	if config.VideoMode != "h264" || config.GPUBackend != "nvenc" || j.Due.After(time.Now().Add(time.Second)) {
		t.Fatalf("retry still has old transcoding options: %+v %+v", config, j)
	}
	if after := st.read().Recordings[0]; after.Status != "finalizing" || len(after.RemuxErrors) > 0 {
		t.Fatalf("stale failures survive retry: %+v", after)
	}
}
