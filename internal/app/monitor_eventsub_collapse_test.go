package app

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEventSubJournalFoldsOldRepeatsWithoutDataLoss(t *testing.T) {
	j := newEventJournal(t.TempDir())
	start := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		e := MonitorEvent{At: start.Add(time.Duration(i) * 30 * time.Second), Level: "warning", Kind: "connection", Code: "eventsub_oauth_retry", Message: "Twitch отклонил refresh token"}
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Append(MonitorEvent{At: start.Add(time.Hour), Level: "info", Kind: "general", Code: "other", Message: "other event"}); err != nil {
		t.Fatal(err)
	}
	raw, err := j.List(MonitorEventFilter{Limit: 200})
	if err != nil || raw.Total != 121 {
		t.Fatalf("raw events changed: %+v, %v", raw, err)
	}
	grouped, err := j.List(MonitorEventFilter{Limit: 20, CollapseEventSubRepeats: true})
	if err != nil || grouped.Total != 2 || len(grouped.Events) != 2 {
		t.Fatalf("grouped events: %+v, %v", grouped, err)
	}
	if got := grouped.Events[1]; got.RepeatCount != 120 || got.FirstAt == nil || !got.FirstAt.Equal(start) || got.At != start.Add(119*30*time.Second) {
		t.Fatalf("wrong fold: %+v", got)
	}
	// Next-page and full export must keep independent pagination semantics.
	page, err := j.List(MonitorEventFilter{Limit: 1, Offset: 1, CollapseEventSubRepeats: true})
	if err != nil || page.Total != 2 || page.Events[0].RepeatCount != 120 {
		t.Fatalf("page broken: %+v %v", page, err)
	}
	req := httptest.NewRequest("GET", "/api/monitor/events?collapse_eventsub_repeats=1", nil)
	filter, err := monitorEventFilter(req)
	if err != nil || !filter.CollapseEventSubRepeats {
		t.Fatalf("filter failed: %+v %v", filter, err)
	}
	_, err = monitorEventFilter(httptest.NewRequest("GET", "/api/monitor/events?collapse_eventsub_repeats=yes", nil))
	if err == nil || !strings.Contains(err.Error(), "collapse") {
		t.Fatal("invalid filter accepted")
	}
}
