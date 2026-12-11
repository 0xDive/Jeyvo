package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestMonitorRedactsCredentialsEmbeddedInURL(t *testing.T) {
	s := redactDiagnostics("https://account:VERY_SECRET_PWD@source.example:443/video?token=TOP_SECRET bearer LONG_ACCESS_SECRET")
	for _, secret := range []string{"VERY_SECRET_PWD", "account", "TOP_SECRET", "LONG_ACCESS_SECRET", "/video"} {
		if strings.Contains(s, secret) {
			t.Fatalf("secret %q leaked in %q", secret, s)
		}
	}
	if !strings.Contains(s, "source.example:443") {
		t.Fatalf("origin unexpectedly hidden: %q", s)
	}
}

func TestMonitorEventFiltersPaginationAndRestart(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	for i, ev := range []MonitorEvent{
		{Level: "info", Kind: "recording", ChannelID: "one", RecordID: "r1", Message: "started"},
		{Level: "warning", Kind: "connection", ChannelID: "one", RecordID: "r1", Code: "network", Message: "retry access_token=SECRETKEY http://site.example/live.m3u8?sig=SECRETSIG"},
		{Level: "error", Kind: "connection", ChannelID: "two", Message: "failed"},
		{Level: "warning", Kind: "connection", ChannelID: "one", Message: "retry second"},
	} {
		ev.At = time.Date(2026, 10, 15, 1, i, 0, 0, time.UTC)
		if err := j.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	page, err := newEventJournal(dir).List(MonitorEventFilter{Level: "warning", ChannelID: "one", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Events) != 1 || !strings.Contains(page.Events[0].Message, "second") {
		t.Fatalf("wrong journal page: %+v", page)
	}
	page, err = j.List(MonitorEventFilter{Level: "warning", ChannelID: "one", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Events) != 1 || page.Events[0].Code != "network" {
		t.Fatalf("pagination: %+v", page)
	}
	s := page.Events[0].Message
	if strings.Contains(s, "SECRET") || strings.Contains(s, "live.m3u8") || !strings.Contains(s, "[скрыто]") {
		t.Fatalf("unsafe log event %q", s)
	}
	_, err = j.List(MonitorEventFilter{Offset: -1})
	if err == nil {
		t.Fatal("negative offset must be rejected")
	}
	page, err = j.List(MonitorEventFilter{Since: time.Date(2026, 10, 15, 1, 2, 0, 0, time.UTC), Limit: 100})
	if err != nil || page.Total != 2 {
		t.Fatalf("date filter: %+v %v", page, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "diagnostics", "events.jsonl"))
	if err != nil || strings.Contains(string(raw), "SECRETSIG") {
		t.Fatalf("unsafe durable diagnostics: %v", err)
	}
}

func TestMonitorEventRotationAndCorruption(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	journalPath := filepath.Join(dir, "diagnostics", "events.jsonl")
	if err := os.MkdirAll(filepath.Dir(journalPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, []byte(strings.Repeat("x", monitorEventRotateBytes)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := j.Append(MonitorEvent{Message: "after rotate", Level: "warning"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journalPath + ".1"); err != nil {
		t.Fatalf("rotation not written: %v", err)
	}
	page, err := j.List(MonitorEventFilter{Limit: 10})
	// Broken lines are skipped. A log line longer than 128KiB is ignored,
	// without allowing the app to crash or return tainted diagnostic records.
	if err == nil && len(page.Events) != 1 {
		t.Fatalf("unexpected events %+v", page)
	}
	if err != nil && !strings.Contains(err.Error(), "token too long") {
		t.Fatal(err)
	}
}

func TestMetricHistoryPersistenceAndBounding(t *testing.T) {
	dir := t.TempDir()
	h := newMetricHistory(dir)
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 120; i++ {
		if err := h.Add(MonitorPoint{At: now.Add(-time.Duration(119-i) * time.Second), CPUPercent: float64(i), CPUSampled: true, RecordingBps: float64(i) * 1000}); err != nil {
			t.Fatal(err)
		}
	}
	loaded := newMetricHistory(dir)
	samples := loaded.History(now.Add(-time.Hour), 20)
	if len(samples.Points) > 20 || len(samples.Points) < 15 {
		t.Fatalf("downsampling %d", len(samples.Points))
	}
	if got := samples.Points[len(samples.Points)-1].CPUPercent; got != 119 {
		t.Fatalf("not latest value %v", got)
	}
	last := loaded.History(now.Add(-time.Hour), 1)
	if len(last.Points) != 1 || last.Points[0].CPUPercent != 119 {
		t.Fatalf("single point: %+v", last)
	}
	// Old disk entries must not appear in the restored 24-hour window.
	if err := loaded.Add(MonitorPoint{At: now.Add(-48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	restored := newMetricHistory(dir)
	if got := restored.History(now.Add(-24*time.Hour), 720); len(got.Points) != 120 {
		t.Fatalf("restored points %d", len(got.Points))
	}
}

func TestMonitorCaptureHealthAndClassification(t *testing.T) {
	now := time.Now()
	stale := now.Add(-50 * time.Second)
	r := Runtime{State: "recording", LastSegmentAt: &stale}
	if health, age := runtimeHealth(r, 60, now); health != "warning" || age != 50 {
		t.Fatalf("stalled: %v %d", health, age)
	}
	if health, _ := runtimeHealth(r, 40, now); health != "critical" {
		t.Fatal(health)
	}
	r.State = "ads"
	if health, _ := runtimeHealth(r, 40, now); health != "waiting" {
		t.Fatal("ads are not video stalls")
	}
	r.State = "recording"
	r.MissingSegments = 2
	fresh := now.Add(-time.Second)
	r.LastSegmentAt = &fresh
	if health, _ := runtimeHealth(r, 40, now); health != "warning" {
		t.Fatal("missing seg must show warning")
	}
	for _, tc := range []struct {
		err  error
		code string
	}{{errStalled, "hls_stalled"}, {errDiskLow, "disk_low"}, {errors.New("HTTP 403"), "auth"}, {errors.New("network connection reset"), "network"}, {errDiscontinuity, "hls_change"}} {
		if got := classifyCaptureFailure(tc.err); got != tc.code {
			t.Errorf("%v => %s, expected %s", tc.err, got, tc.code)
		}
	}
}

func TestMonitorAPIExportAndRedactedReport(t *testing.T) {
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.addChannel(Channel{ID: "old", Name: "known", URL: "https://twitch.tv/known", Quality: "best", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, store, http.DefaultClient)
	defer m.wait()
	// State from previous runs may contain a signed playlist URL in error text.
	m.runtimes["old"] = Runtime{State: "error", Detail: "https://user:VERYSECRETPASSWORD@cdn.example/live.m3u8?sig=SECRET_SIG"}
	if err := m.diagnostics.Append(MonitorEvent{Level: "error", Kind: "connection", Message: "bad access_token=SECRET_IN_EVENT"}); err != nil {
		t.Fatal(err)
	}
	if err := m.telemetry.Add(MonitorPoint{At: time.Now().UTC(), CPUPercent: 2.5}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.log"), []byte("x Authorization: Bearer SUPERSECRETBIGTOKEN1234567890\nsecond server line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store.appendEvent("error", "access_token=OLDSECRET")
	srv := httptest.NewServer(newHandler(store, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	for _, tc := range []struct{ path, content string }{{"/api/monitor/snapshot", "application/json"}, {"/api/monitor/history?range=1h", "application/json"}, {"/api/monitor/events?level=error&limit=10", "application/json"}, {"/api/monitor/events/export", "application/x-ndjson"}, {"/api/monitor/report", "application/zip"}} {
		resp, err := srv.Client().Get(srv.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), tc.content) {
			t.Fatalf("%s: %v %s", tc.path, resp.Status, resp.Header.Get("Content-Type"))
		}
		if bytes.Contains(body, []byte("SECRET_IN_EVENT")) || bytes.Contains(body, []byte("OLDSECRET")) || bytes.Contains(body, []byte("VERYSECRETPASSWORD")) {
			t.Fatalf("sensitive data in %s", tc.path)
		}
		if tc.path == "/api/monitor/report" {
			z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, f := range z.File {
				names[f.Name] = true
				rc, e := f.Open()
				if e != nil {
					t.Fatal(e)
				}
				data, e := io.ReadAll(rc)
				rc.Close()
				if e != nil {
					t.Fatal(e)
				}
				if bytes.Contains(data, []byte("SUPERSECRET")) || bytes.Contains(data, []byte("SECRET_IN_EVENT")) {
					t.Fatalf("secret in diagnostic ZIP %s", f.Name)
				}
			}
			for _, name := range []string{"summary.json", "events.json", "metrics.json", "server.log", "recording-status.json"} {
				if !names[name] {
					t.Fatalf("missing report file %s", name)
				}
			}
			if names["state.json"] {
				t.Fatal("private state exported")
			}
		}
	}
	for _, path := range []string{"/api/monitor/events?limit=5000", "/api/monitor/events?since=tomorrow", "/api/monitor/history?range=year"} {
		res, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 400 {
			t.Fatalf("invalid filter %q accepted: %v", path, res.StatusCode)
		}
		res.Body.Close()
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/monitor/report", nil)
	req.Header.Set("Origin", "http://attacker.test")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 403 {
		t.Fatalf("report cross-site access: %v", res.StatusCode)
	}
	res.Body.Close()
	res, err = srv.Client().Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err = json.NewDecoder(res.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	b, _ := json.Marshal(state["events"])
	if bytes.Contains(b, []byte("OLDSECRET")) {
		t.Fatal("legacy events exposed unredacted")
	}
}
