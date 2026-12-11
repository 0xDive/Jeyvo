package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestAnalyticsActualRecordedData(t *testing.T) {
	now := time.Date(2026, 10, 16, 11, 30, 0, 0, time.UTC)
	today := now.Add(-time.Hour)
	lastNight := time.Date(2026, 10, 15, 23, 50, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -31)
	data := DiskState{Channels: []Channel{{ID: "one", Name: "One", Enabled: true}}}
	data.Recordings = []Record{
		{ID: "r1", ChannelID: "one", Name: "One", Status: "done", Bytes: 200, DurationSeconds: 3600, StartedAt: today, Reconnects: 2, MissingSegments: 0},
		{ID: "r2", ChannelID: "one", Name: "One", Status: "done", CaptureEndState: "incomplete", Bytes: 100, DurationSeconds: 1800, StartedAt: lastNight, MissingSegments: 3, RecoveredSegments: 2},
		{ID: "r3", ChannelID: "gone", Name: "Previously removed", Status: "interrupted", Bytes: 30, DurationSeconds: 300, StartedAt: lastNight},
		{ID: "before", ChannelID: "one", Status: "incomplete", Bytes: 9999, StartedAt: old},
	}
	j := newEventJournal(t.TempDir())
	for _, ev := range []MonitorEvent{
		{At: today, Kind: "recording", Code: "no_segments", Message: "HLS failed token=SECRET"},
		{At: today, Kind: "automation", Code: "capture_queued", Message: "waiting"},
		{At: lastNight, Kind: "automation", Code: "schedule_end", Message: "window closed"},
		{At: old, Kind: "automation", Code: "probe_cooldown", Message: "too old"},
	} {
		if err := j.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	got, err := buildAnalytics(data, j, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals.Recordings != 3 || got.Totals.Complete != 1 || got.Totals.Incomplete != 1 || got.Totals.Interrupted != 1 {
		t.Fatalf("wrong record state totals: %+v", got.Totals)
	}
	if got.Totals.Bytes != 330 || got.Totals.MissingSegments != 3 || got.Totals.Reconnects != 2 || got.Totals.RecoveredSegments != 2 {
		t.Fatalf("wrong totals: %+v", got.Totals)
	}
	if got.Incidents.LiveWithoutSegments != 1 || got.Incidents.WaitingForSlot != 1 || got.Incidents.ScheduleStops != 1 || got.Incidents.ProbeCooldowns != 0 {
		t.Fatalf("wrong incident stats: %+v", got.Incidents)
	}
	if len(got.Daily) != 30 || got.Daily[29].Recordings != 1 || got.Daily[28].Recordings != 2 {
		t.Fatalf("UTC days: %+v", got.Daily[len(got.Daily)-2:])
	}
	if len(got.Channels) != 2 || got.Channels[0].Recordings != 2 || got.Channels[1].Enabled {
		t.Fatalf("channel analytics: %+v", got.Channels)
	}
	if strings.Contains(got.Methodology, "100%") {
		t.Fatal("undocumented claims")
	}
}

func TestAnalyticsAttentionBoundedSortedAndCaptureOnly(t *testing.T) {
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	data := DiskState{}
	for i := 0; i < 30; i++ {
		data.Recordings = append(data.Recordings, Record{
			ID: fmt.Sprintf("rec-%02d", i), ChannelID: "c", Name: "Example",
			Status: "done", CaptureEndState: "incomplete",
			StartedAt: now.Add(-time.Duration(i) * time.Hour), DurationSeconds: 7200,
		})
	}
	data.Recordings = append(data.Recordings, Record{ID: "ok", Status: "done", StartedAt: now.Add(-time.Minute)})
	data.Recordings = append(data.Recordings, Record{ID: "old", Status: "incomplete", StartedAt: now.AddDate(0, 0, -95)})
	got, err := buildAnalytics(data, nil, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals.Incomplete != 30 || len(got.Attention) != 8 {
		t.Fatalf("totals/attention: %+v", got)
	}
	for i, item := range got.Attention {
		want := fmt.Sprintf("rec-%02d", i)
		if item.ID != want || item.Status != "incomplete" {
			t.Fatalf("attention %d: %+v, wanted %s", i, item, want)
		}
	}
	encoded, _ := json.Marshal(got.Attention)
	if strings.Contains(string(encoded), "recordings_root") || strings.Contains(string(encoded), "reason") {
		t.Fatal("attention leaks private diagnostic data")
	}
}

func TestAnalyticsMidnightUTCAndNoInventedMissedStreams(t *testing.T) {
	now := time.Date(2026, 10, 16, 0, 0, 2, 0, time.UTC)
	before := now.Add(-3 * time.Second)
	data := DiskState{Recordings: []Record{{ID: "old", Status: "done", StartedAt: before}, {ID: "new", Status: "done", StartedAt: now.Add(-time.Second)}}}
	got, err := buildAnalytics(data, nil, now, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals.Recordings != 2 || got.Daily[6].Recordings != 1 || got.Daily[5].Recordings != 1 {
		t.Fatalf("midnight UTC buckets wrong: %+v", got.Daily)
	}
	if got.Incidents.LiveWithoutSegments != 0 || got.Incidents.WaitingForSlot != 0 {
		t.Fatal("missing broadcasts inferred from empty schedule")
	}
	if got.Incidents.EventsAvailable {
		t.Fatal("nil journal shown as available")
	}
	if _, err := buildAnalytics(data, nil, now, 365); err == nil {
		t.Fatal("invalid period accepted")
	}
}

func TestAnalyticsCalendarUsesRealSchedule(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Riga")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 11, 22, 30, 0, 0, loc) // Sunday
	ch := Channel{ID: "live", Name: "Overnight", Enabled: true, Automation: scheduled([]int{7}, "23:00", "02:00")}
	// Second overlapping Sunday interval must not split or duplicate the
	// overall recording window.
	ch.Automation.Windows = append(ch.Automation.Windows, CaptureWindow{Days: []int{7}, Start: "23:30", End: "01:00"})
	data := DiskState{Channels: []Channel{ch, {ID: "default", Name: "All day", Enabled: true}, {ID: "disabled", Enabled: false}}}
	got, err := calendarFromSchedules(data, start.UTC(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Disabled != 1 || len(got.Always) != 1 || len(got.Slots) != 1 {
		t.Fatalf("calendar %+v", got)
	}
	wantStart := time.Date(2026, 10, 11, 23, 0, 0, 0, loc)
	wantEnd := time.Date(2026, 10, 12, 2, 0, 0, 0, loc)
	if !got.Slots[0].Start.Equal(wantStart) || !got.Slots[0].End.Equal(wantEnd) {
		t.Fatalf("unexpected interval %+v", got.Slots[0])
	}
	if got.Slots[0].Ongoing {
		t.Fatal("upcoming window shown as already started")
	}
	// A visit during the window shows the remainder, never a duplicated one.
	inside := time.Date(2026, 10, 12, 0, 30, 0, 0, loc).UTC()
	got, _ = calendarFromSchedules(data, inside, 7)
	if len(got.Slots) == 0 || !got.Slots[0].Ongoing || !got.Slots[0].Start.Equal(inside) {
		t.Fatalf("ongoing %+v", got.Slots)
	}
	if _, err := calendarFromSchedules(data, start.UTC(), 30); err == nil {
		t.Fatal("accepted too many days")
	}
}

func TestAnalyticsAPISecurityPaginationAndExport(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); m.wait() }()
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	for _, ev := range []MonitorEvent{
		{At: time.Now().Add(-time.Minute), Kind: "automation", Code: "probe_cooldown", Message: "pause token=VERYSECRET"},
		{At: time.Now(), Kind: "automation", Code: "capture_queued", Message: "waiting"},
		{At: time.Now(), Kind: "recording", Code: "no_segments", Message: "not automation"},
	} {
		if err := m.diagnostics.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	req := func(path, origin string) (int, []byte, http.Header) {
		t.Helper()
		request, _ := http.NewRequest("GET", srv.URL+path, nil)
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		resp, err := srv.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body, resp.Header
	}
	for _, path := range []string{"/api/analytics/summary?days=8", "/api/analytics/calendar?days=90", "/api/analytics/automation?limit=1000", "/api/analytics/automation?offset=-1"} {
		if code, _, _ := req(path, ""); code != 400 {
			t.Fatalf("%s returned %d", path, code)
		}
	}
	if code, _, _ := req("/api/analytics/export?days=7", "http://attacker.example"); code != 403 {
		t.Fatalf("cross origin %d", code)
	}
	code, body, _ := req("/api/analytics/automation?days=7&limit=1&offset=1", "")
	if code != 200 {
		t.Fatalf("activity returned %d %s", code, body)
	}
	var page MonitorEventPage
	if json.Unmarshal(body, &page) != nil || page.Total != 2 || len(page.Events) != 1 || page.Events[0].Code != "probe_cooldown" {
		t.Fatalf("activity %+v", page)
	}
	if strings.Contains(string(body), "VERYSECRET") {
		t.Fatal("secret leaked in API")
	}
	if code, _, _ := req("/api/monitor/events?kind=automation", ""); code != 200 {
		t.Fatalf("monitor kind automation returned %d", code)
	}
	code, body, hdr := req("/api/analytics/export?days=7", "")
	if code != 200 || !strings.Contains(hdr.Get("Content-Disposition"), "attachment") {
		t.Fatalf("export %d, %v", code, hdr)
	}
	if !strings.Contains(string(body), `"methodology"`) || strings.Contains(string(body), "VERYSECRET") {
		t.Fatalf("unsafe export: %s", body)
	}
	if code, body, _ := req("/api/analytics/calendar?days=7", ""); code != 200 || !strings.Contains(string(body), `"slots":[]`) {
		t.Fatalf("empty calendar %d %s", code, body)
	}
	if code, _, _ := req("/api/analytics/not-there", ""); code != 404 {
		t.Fatalf("invalid endpoint %d", code)
	}
}

func TestAnalyticsTwitchEvidenceNeedsTwoEdgesAndChecksVideo(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	j := newEventJournal(t.TempDir())
	on := func(at time.Time, channel string) {
		if err := j.Append(MonitorEvent{At: at, Kind: "connection", ChannelID: channel, Code: "twitch_stream_online", Message: "stream online"}); err != nil {
			t.Fatal(err)
		}
	}
	off := func(at time.Time, channel string) {
		if err := j.Append(MonitorEvent{At: at, Kind: "connection", ChannelID: channel, Code: "twitch_stream_offline", Message: "stream offline"}); err != nil {
			t.Fatal(err)
		}
	}
	start := now.Add(-4 * time.Hour)
	// Normal Twitch stream not recorded, even though the channel's schedule
	// may be closed. This is a witnessed missed capture, not an inferred one.
	on(start, "missed")
	off(start.Add(time.Hour), "missed")
	// Only online, or only offline, cannot prove a completed broadcast.
	on(start.Add(time.Hour), "no-offline")
	off(start.Add(time.Hour), "no-online")
	// Repeated online replaces an unmatched boundary; no double counting.
	on(start, "captured")
	on(start.Add(5*time.Minute), "captured")
	off(start.Add(2*time.Hour), "captured")
	data := DiskState{Recordings: []Record{{
		ID: "rec", ChannelID: "captured", Status: "done", Bytes: 512,
		StartedAt: start.Add(time.Hour),
	}}}
	got, err := buildAnalytics(data, j, now, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Incidents.TwitchObserved != 2 || got.Incidents.TwitchWithoutRecord != 1 {
		t.Fatalf("false positive or missing Twitch coverage: %+v", got.Incidents)
	}
	// No video or a record from a different time must not match the stream.
	data.Recordings[0].StartedAt = now.Add(-10 * time.Minute)
	got, err = buildAnalytics(data, j, now, 7)
	if err != nil || got.Incidents.TwitchWithoutRecord != 2 {
		t.Fatalf("wrong non-overlap: %+v (%v)", got.Incidents, err)
	}
	// A journal that has lost the online event must not manufacture a miss.
	j2 := newEventJournal(t.TempDir())
	if err := j2.Append(MonitorEvent{At: now.Add(-time.Hour), ChannelID: "lost", Code: "twitch_stream_offline"}); err != nil {
		t.Fatal(err)
	}
	noEvidence, err := buildAnalytics(DiskState{}, j2, now, 7)
	if err != nil || noEvidence.Incidents.TwitchWithoutRecord != 0 {
		t.Fatalf("unpaired offline counted: %+v", noEvidence.Incidents)
	}
}

func TestQueueWaitCreatesOnePersistentDiagnostic(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.data.Settings.MaxConcurrentCaptures = 1
	st.mu.Unlock()
	root, cancelRoot := context.WithCancel(context.Background())
	m := newManager(root, st, http.DefaultClient)
	defer func() { cancelRoot(); m.wait() }()
	busy := &worker{channel: Channel{ID: "busy"}}
	waiting := &worker{channel: Channel{ID: "waiting", Name: "Waiting"}}
	if ok, _ := m.captureGate.TryAcquire(busy, 1); !ok {
		t.Fatal("failed to hold slot")
	}
	ctx, cancel := context.WithCancel(root)
	ended := make(chan struct{})
	go func() { defer close(ended); _ = m.acquireCaptureSlot(ctx, waiting) }()
	// Wait for the durable event rather than a time-based guess.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		page, err := m.diagnostics.List(MonitorEventFilter{Kind: "automation", Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("cancel did not interrupt queue")
	}
	m.captureGate.Release(busy)
	page, err := newEventJournal(st.file[:len(st.file)-len("state.json")]).List(MonitorEventFilter{Kind: "automation", Limit: 50})
	if err != nil || page.Total != 1 || page.Events[0].Code != "capture_queued" {
		t.Fatalf("expected one durable queue event: %+v %v", page, err)
	}
}

func TestCalendarDaylightSavingTransitions(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Riga")
	if err != nil {
		t.Fatal(err)
	}
	a := scheduled([]int{7}, "03:00", "05:00")
	// The first 03:00 during the fall-back hour is UTC+3; time.Date picks
	// UTC+2. The calendar should start at the *first* 03:00, like the worker.
	before := time.Date(2026, 10, 25, 2, 30, 0, 0, loc)
	c := Channel{ID: "dst", Name: "DST", Enabled: true, Automation: a}
	slots, err := calendarFromSchedules(DiskState{Channels: []Channel{c}}, before.UTC(), 7)
	if err != nil || len(slots.Slots) == 0 {
		t.Fatalf("fall calendar %+v: %v", slots, err)
	}
	firstFold := time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC)
	if !slots.Slots[0].Start.Equal(firstFold) {
		t.Fatalf("fall start: %v expected %v", slots.Slots[0].Start, firstFold)
	}
	// At the spring jump 03:30 does not exist. The worker sees 04:00 as
	// within [03:30, 05:00), so the calendar must begin at 04:00 local.
	spring := scheduled([]int{7}, "03:30", "05:00")
	preJump := time.Date(2027, 3, 28, 2, 30, 0, 0, loc)
	c.Automation = spring
	slots, err = calendarFromSchedules(DiskState{Channels: []Channel{c}}, preJump.UTC(), 7)
	if err != nil || len(slots.Slots) == 0 {
		t.Fatalf("spring calendar %+v: %v", slots, err)
	}
	want := time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC) // 04:00 EEST
	if !slots.Slots[0].Start.Equal(want) {
		t.Fatalf("spring start: %v want %v", slots.Slots[0].Start, want)
	}
}
