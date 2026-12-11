package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func TestPaginatedHistoryAndRetryableJobsAPI(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 65; i++ {
		if err = store.addRecord(Record{ID: "id_" + strconv.Itoa(i), Name: "Nelya", Title: "Stream", Status: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, store, http.DefaultClient)
	defer func() { cancel(); mgr.wait() }()
	_, err = mgr.queue.Enqueue(jobs.Job{ID: "notify_example", Kind: jobs.Notify, Body: "SECRET_ONLY_IN_PRIVATE_OUTBOX"})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(newHandler(store, mgr, http.DefaultClient, webui.Static()))
	defer web.Close()
	res, err := web.Client().Get(web.URL + "/api/recordings?limit=10&offset=55&q=nelya")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Records []Record `json:"records"`
		Total   int      `json:"total"`
	}
	if err = json.NewDecoder(res.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if page.Total != 65 || len(page.Records) != 10 {
		t.Fatalf("bad page: %d %d", page.Total, len(page.Records))
	}
	res, err = web.Client().Get(web.URL + "/api/jobs")
	if err != nil {
		t.Fatal(err)
	}
	var jobsOutput struct {
		Jobs []map[string]any `json:"jobs"`
	}
	err = json.NewDecoder(res.Body).Decode(&jobsOutput)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobsOutput.Jobs) == 0 {
		t.Fatal("queue not visible")
	}
	for _, j := range jobsOutput.Jobs {
		if _, exists := j["body"]; exists {
			t.Fatal("sensitive notification exposed by API")
		}
	}
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/api/jobs/notify_example/retry", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	res, err = web.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("retry rejected: %s", res.Status)
	}
	res.Body.Close()
}
