package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func TestIntegrityCenterDifferentiatesLevelsAndFileChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(path, []byte("sample testing bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	base := Record{ID: "sample", Name: "Channel", Status: "done", Files: []Part{{Path: path, Bytes: info.Size()}}, Verification: mediaverify.Result{Status: "verified", CheckedAt: time.Now().Add(time.Minute), Warning: "FFprobe и 3 контрольные перемотки пройдены; полное декодирование не проводилось"}}
	row := integrityState(base, true)
	if row.State != "seek" {
		t.Fatalf("seek must not be reported as full: %#v", row)
	}
	base.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена"
	if got := integrityState(base, true).State; got != "full" {
		t.Fatalf("full state = %s", got)
	}
	base.RecoveryPartial = true
	if got := integrityState(base, true).State; got != "partial" {
		t.Fatalf("partial state = %s", got)
	}
	base.RecoveryPartial = false
	base.Files[0].Bytes = 1
	if got := integrityState(base, true).State; got != "changed" {
		t.Fatalf("unexpected changed state: %s", got)
	}
	base.Files[0].Bytes = info.Size()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := integrityState(base, true).State; got != "missing" {
		t.Fatalf("unexpected missing state: %s", got)
	}
}

func TestIntegrityOverviewPaginatedAndFiltersMissing(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "one.mp4")
	if err := os.WriteFile(p, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	records := []Record{
		{ID: "one", Name: "Streamer", Status: "done", StartedAt: time.Unix(1, 0), Files: []Part{{Path: p, Bytes: 4}}},
		{ID: "two", Name: "Streamer", Status: "done", StartedAt: time.Unix(2, 0), Files: []Part{{Path: filepath.Join(dir, "not-found.mp4"), Bytes: 100}}},
	}
	report := buildIntegrityOverview(records, "", "missing", 0, 10)
	if report.Total != 1 || len(report.Items) != 1 || report.Items[0].ID != "two" || report.Counts["missing"] != 1 {
		t.Fatalf("filter missing: %+v", report)
	}
	report = buildIntegrityOverview(records, "", "", 0, 1)
	if report.Total != 2 || len(report.Items) != 1 || report.Items[0].ID != "two" {
		t.Fatalf("sort/paging: %+v", report)
	}
	report = buildIntegrityOverview(records, "", "", 1, 1)
	if report.Total != 2 || len(report.Items) != 1 || report.Items[0].ID != "one" {
		t.Fatalf("next page: %+v", report)
	}
}

func TestStreamerHistoryKeepsCopiesAndSeparatesOtherBroadcasters(t *testing.T) {
	t0 := time.Date(2026, 10, 20, 20, 0, 0, 0, time.UTC)
	state := DiskState{Channels: []Channel{{ID: "local-a", URL: "https://www.twitch.tv/stintik", Name: "Stintik"}}, Recordings: []Record{
		{ID: "live", ChannelID: "local-a", Name: "Friendly alias", Platform: "twitch", Title: "Playing today", StartedAt: t0, DurationSeconds: 3600, Status: "done"},
		{ID: "vod", Name: "stintik", Platform: "twitch", Title: "Playing today", ImportVODID: "2989617750", StartedAt: t0.Add(2 * time.Minute), DurationSeconds: 3500, Status: "done"},
		{ID: "repeat", Name: "stintik", Platform: "twitch", ImportVODID: "2989617750", StartedAt: t0.Add(2 * time.Minute), DurationSeconds: 3500, Status: "done"},
		{ID: "unrelated", Name: "different_user", Platform: "twitch", Title: "Playing today", StartedAt: t0.Add(3 * time.Minute), DurationSeconds: 3500, Status: "done"},
		{ID: "next-day", ChannelID: "local-a", Name: "Friendly alias", Platform: "twitch", StartedAt: t0.Add(26 * time.Hour), DurationSeconds: 3500, Status: "done"},
	}}
	got := buildStreamerHistory(state, "")
	if got.TotalSessions != 3 {
		t.Fatalf("expected 3 sessions, got %+v", got)
	}
	found := false
	for _, s := range got.Sessions {
		if len(s.Copies) == 3 {
			found = true
			if s.Match != "possible_overlap" {
				t.Fatalf("captured copy must remain provisional, got %s", s.Match)
			}
		}
	}
	if !found {
		t.Fatal("did not preserve three separate source copies in same broadcast")
	}
	if filtered := buildStreamerHistory(state, "Playing today"); len(filtered.Sessions) != 2 {
		t.Fatalf("search selected %d sessions, want 2", len(filtered.Sessions))
	}
}

func TestStreamerHistoryDoesNotGroupIdenticalTitlesWithoutTime(t *testing.T) {
	t0 := time.Now().UTC()
	records := []Record{{ID: "a", Name: "one", Title: "same title", Platform: "twitch", StartedAt: t0, DurationSeconds: 300},
		{ID: "b", Name: "one", Title: "same title", Platform: "twitch", StartedAt: t0.Add(24 * time.Hour), DurationSeconds: 300},
		{ID: "c", Name: "two", Title: "same title", Platform: "twitch", StartedAt: t0, DurationSeconds: 300}}
	if got := buildStreamerHistory(DiskState{Recordings: records}, ""); got.TotalSessions != 3 {
		t.Fatalf("unexpected merge: %+v", got)
	}
}

func TestIntegrityCenterEndpoints(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	p := filepath.Join(root, "test.ts")
	if err := os.WriteFile(p, []byte("test bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "rec", Name: "Test", Status: "done", Files: []Part{{Path: p, Bytes: 10}}}); err != nil {
		t.Fatal(err)
	}
	code, result := requestLibrary44(t, srv.URL, "GET", "/api/integrity?limit=10&offset=0", "")
	if code != 200 || result["total"] != float64(1) {
		t.Fatalf("GET integrity: %d %#v", code, result)
	}
	code, result = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history", "")
	if code != 200 || result["total_sessions"] != float64(1) {
		t.Fatalf("GET history: %d %#v", code, result)
	}
	code, result = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history?limit=1&offset=1", "")
	if code != 200 || result["total_sessions"] != float64(1) || len(result["sessions"].([]any)) != 0 {
		t.Fatalf("history pagination: %d %#v", code, result)
	}
	code, _ = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history?limit=9999", "")
	if code != 400 {
		t.Fatalf("oversized history page was accepted: %d", code)
	}
	code, _ = requestLibrary44(t, srv.URL, "GET", "/api/integrity?limit=9999", "")
	if code != 400 {
		t.Fatalf("oversized page was accepted: %d", code)
	}
	code, _ = requestLibrary44(t, srv.URL, "POST", "/api/integrity/verify", `{"mode":"full","scope":"all","limit":21}`)
	if code != 400 {
		t.Fatalf("oversized verify batch was accepted: %d", code)
	}
	code, result = requestLibrary44(t, srv.URL, "POST", "/api/integrity/verify", `{"mode":"fast","scope":"unchecked","limit":1}`)
	if code != 202 || result["queued"] != float64(1) {
		t.Fatalf("enqueue verify: %d %#v", code, result)
	}
	code, result = requestLibrary44(t, srv.URL, "POST", "/api/integrity/verify", `{"mode":"fast","scope":"unchecked","limit":1}`)
	if code != 202 || result["queued"] != float64(0) {
		t.Fatalf("double-queued verify: %d %#v", code, result)
	}
}

func TestHistoryExactVODIDAndChatFileReality(t *testing.T) {
	dir := t.TempDir()
	chatPath := filepath.Join(dir, "existing.chat.jsonl")
	if err := os.WriteFile(chatPath, []byte(`{"user":"Viewer","text":"Hello"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	records := []Record{
		{ID: "vod-a", Name: "streamer", Platform: "twitch", ImportVODID: "98765432", StartedAt: started, DurationSeconds: 1200, ChatFile: chatPath},
		{ID: "vod-b", Name: "streamer", Platform: "twitch", ImportVODID: "98765432", StartedAt: started.Add(26 * time.Hour), DurationSeconds: 1200, ChatFile: filepath.Join(dir, "missing.chat.jsonl")},
	}
	result := buildStreamerHistory(DiskState{Recordings: records}, "")
	if result.TotalSessions != 1 || result.Sessions[0].Match != "same_vod" {
		t.Fatalf("exact ID should be strong: %+v", result)
	}
	if len(result.Sessions[0].Copies) != 2 || !result.Sessions[0].Copies[0].HasChat || result.Sessions[0].Copies[1].HasChat {
		t.Fatalf("wrong chat attribution: %+v", result)
	}
}
