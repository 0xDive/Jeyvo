package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestHistoryAPIRespectsSelectedPeriodEvenIfDataOnlyAtEnd(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, http.DefaultClient)
	if err := m.telemetry.Add(MonitorPoint{At: time.Now().UTC().Add(-2 * time.Minute), CPUPercent: 3, CPUSampled: true}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	for _, tc := range []struct {
		value  string
		window time.Duration
	}{{"15m", 15 * time.Minute}, {"1h", time.Hour}, {"6h", 6 * time.Hour}, {"24h", 24 * time.Hour}} {
		resp, err := srv.Client().Get(srv.URL + "/api/monitor/history?range=" + tc.value)
		if err != nil {
			t.Fatal(err)
		}
		var history MonitorHistory
		err = json.NewDecoder(resp.Body).Decode(&history)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(history.Points) != 1 {
			t.Fatal("unexpected points", tc.value, len(history.Points))
		}
		elapsed := history.WindowEnd.Sub(history.WindowStart)
		if elapsed < tc.window-time.Second || elapsed > tc.window+time.Second {
			t.Fatalf("bad range %s: %s", tc.value, elapsed)
		}
		if history.WindowEnd.Sub(history.Points[0].At) < time.Minute {
			t.Fatal("point time incorrect")
		}
	}
}
