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

func TestVODImportIsNotCalledMissingRecordingWhileDownloading(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	job := jobs.Job{ID: "runningvod01", Kind: jobs.ImportVOD, RecordID: "vod_runningvod01", Body: `{"url":"https://www.twitch.tv/videos/2989617750","video":true,"quality":"best"}`}
	if _, err := m.queue.Enqueue(job); err != nil {
		t.Fatal(err)
	}
	_, ok, err := m.queue.ClaimMedia(time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: %v", err)
	}
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL + "/api/jobs/page?view=active&group=operation")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result struct {
		Items []struct {
			RecordName   string `json:"record_name"`
			RecordExists bool   `json:"record_exists"`
		} `json:"items"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].RecordExists || !strings.Contains(result.Items[0].RecordName, "2989617750") || strings.Contains(result.Items[0].RecordName, "недоступна") {
		t.Fatalf("confusing pending VOD state: %+v", result)
	}
}
