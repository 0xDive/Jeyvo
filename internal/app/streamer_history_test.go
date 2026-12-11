package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestStreamerHistoryStableLoginAndUnrelatedArchives(t *testing.T) {
	t0 := time.Date(2026, 10, 21, 17, 0, 0, 0, time.UTC)
	state := DiskState{Channels: []Channel{{ID: "renamed", Name: "New Name", URL: "https://twitch.tv/not_stintik"}}, Recordings: []Record{
		{ID: "capture", ChannelID: "renamed", TwitchLogin: "Stintik", Platform: "twitch", Name: "OLD CHANNEL", Title: "abc", StartedAt: t0, DurationSeconds: 3600},
		{ID: "vod1", ImportChannelLogin: "stintik", Platform: "twitch", Name: "Display Name", ImportVODID: "111111", StartedAt: t0.Add(time.Minute), DurationSeconds: 3500},
		{ID: "vod2", ImportChannelLogin: "stintik", Platform: "twitch", Name: "Display Name", ImportVODID: "222222", StartedAt: t0.Add(2 * time.Minute), DurationSeconds: 3400},
	}}
	got := buildStreamerHistory(state, "")
	if got.TotalSessions != 2 || got.PossibleSessions != 1 || len(got.Streamers) != 1 || got.Streamers[0].Key != "twitch:stintik" {
		t.Fatalf("separate VOD IDs must not fuse even via the same capture: %+v", got)
	}
	for _, s := range got.Sessions {
		if len(s.Copies) > 2 {
			t.Fatalf("two different VODs merged: %+v", s)
		}
	}
	if got := buildStreamerHistory(state, "222222"); got.TotalSessions != 1 || got.Sessions[0].Copies[0].VODID != "222222" {
		t.Fatalf("VOD ID must be searchable across all copies: %+v", got)
	}
}

func TestStreamerHistoryUnknownVODTimeNotOverlapProof(t *testing.T) {
	t0 := time.Now().UTC()
	unknown := false
	data := DiskState{Recordings: []Record{
		{ID: "live", Name: "testchannel", Platform: "twitch", StartedAt: t0, DurationSeconds: 900},
		{ID: "vod", Name: "testchannel", Platform: "twitch", ImportVODID: "100000", ImportBroadcastKnown: &unknown, StartedAt: t0, DurationSeconds: 900},
	}}
	got := buildStreamerHistory(data, "")
	if got.TotalSessions != 2 || got.Sessions[0].Match != "independent" {
		t.Fatalf("download time must not be treated as broadcast time: %+v", got)
	}
	vod := buildStreamerHistoryWithOptions(data, historyOptions{Source: "vod"})
	if vod.TotalSessions != 1 || !vod.Sessions[0].Copies[0].ApproximateTime {
		t.Fatalf("unknown broadcast time must be explicit: %+v", vod)
	}
}

func TestStreamerHistoryFiltersAndStablePagingCounts(t *testing.T) {
	t0 := time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC)
	recs := []Record{
		{ID: "live", Name: "one", Platform: "twitch", StartedAt: t0, DurationSeconds: 3600},
		{ID: "vod", Name: "one", Platform: "twitch", ImportVODID: "222222", StartedAt: t0.Add(time.Minute), DurationSeconds: 3500},
		{ID: "other", Name: "two", Platform: "kick", StartedAt: t0.Add(-24 * time.Hour), DurationSeconds: 3600},
	}
	data := DiskState{Recordings: recs}
	opts := historyOptions{Source: "mixed", Days: 7, Now: t0.Add(1 * time.Hour)}
	got := buildStreamerHistoryWithOptions(data, opts)
	if got.TotalSessions != 1 || got.TotalCopies != 2 || got.AvailableSessions != 1 || got.PossibleSessions != 1 || len(got.Streamers) != 1 {
		t.Fatalf("bad mixed/source filter: %+v", got)
	}
	opts.Streamer = "kick:two"
	got = buildStreamerHistoryWithOptions(data, opts)
	if got.TotalSessions != 0 || got.AvailableSessions != 1 || len(got.Streamers) != 1 {
		t.Fatalf("wrong selected streamer counts: %+v", got)
	}
	opts = historyOptions{Source: "captured", Search: "other", Days: 7, Now: t0.Add(1 * time.Hour)}
	got = buildStreamerHistoryWithOptions(data, opts)
	if got.TotalSessions != 1 || got.Sessions[0].Copies[0].RecordID != "other" {
		t.Fatalf("record IDs not searched: %+v", got)
	}
	opts.Match = "possible_overlap"
	if got = buildStreamerHistoryWithOptions(data, opts); got.TotalSessions != 0 {
		t.Fatalf("match filter must apply before paging: %+v", got)
	}
}

func historyScanFixture442(t *testing.T) (DiskState, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{}
	now := time.Now().UTC()
	data := DiskState{}
	for _, item := range []struct{ id, text string }{{"original", "media bytes A"}, {"copy", "media bytes A"}, {"same-size-different", "media bytes B"}} {
		p := filepath.Join(dir, item.id+".mp4")
		if err := os.WriteFile(p, []byte(item.text), 0600); err != nil {
			t.Fatal(err)
		}
		paths[item.id] = p
		data.Recordings = append(data.Recordings, Record{ID: item.id, Name: "tester", Platform: "twitch", Status: "done", StartedAt: now.Add(time.Duration(len(data.Recordings)) * 30 * time.Hour), Files: []Part{{Path: p, Bytes: int64(len(item.text))}}, Bytes: int64(len(item.text))})
	}
	return data, paths
}

func waitHistoryScan442(t *testing.T, scanner *historyDuplicateScanner) historyDuplicateStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status := scanner.snapshot()
		if status.Completed && !status.Running {
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("history scanner timed out")
	return historyDuplicateStatus{}
}

func TestStreamerHistoryExactSHA256AndInvalidation(t *testing.T) {
	data, paths := historyScanFixture442(t)
	scan := new(historyDuplicateScanner)
	if status := scan.snapshot(); status.Completed || status.Running {
		t.Fatalf("scan must be opt-in: %+v", status)
	}
	initial := buildStreamerHistoryWithOptions(data, historyOptions{Fingerprints: scan.validFingerprints(data.Recordings)})
	if initial.TotalSessions != 3 || initial.ExactSessions != 0 {
		t.Fatalf("independent recordings must not merge by filename or size: %+v", initial)
	}
	queued, err := scan.begin(data)
	if err != nil || !queued.Running || queued.Candidates != 3 {
		t.Fatalf("scan start: %+v %v", queued, err)
	}
	status := waitHistoryScan442(t, scan)
	if status.Scanned != 3 || status.ExactGroups != 1 || status.Skipped != 0 {
		t.Fatalf("scan did not verify exact files: %+v", status)
	}
	digests := scan.validFingerprints(data.Recordings)
	if len(digests) != 2 || digests["original"] == "" || digests["copy"] != digests["original"] || digests["same-size-different"] != "" {
		t.Fatalf("false positive SHA match: %#v", digests)
	}
	got := buildStreamerHistoryWithOptions(data, historyOptions{Fingerprints: digests})
	if got.TotalSessions != 2 || got.ExactSessions != 1 {
		t.Fatalf("exact bytes must group even across different dates: %+v", got)
	}
	st, err := os.Stat(paths["copy"])
	if err != nil {
		t.Fatal(err)
	}
	// A file update with unchanged size must invalidate the historical digest.
	if err = os.WriteFile(paths["copy"], []byte("media bytes C"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(paths["copy"], st.ModTime().Add(time.Second), st.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := scan.validFingerprints(data.Recordings); len(got) != 0 {
		t.Fatalf("modified file kept exact proof: %#v", got)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("scan touched/removed original %s: %v", p, err)
		}
	}
}

func TestStreamerHistorySkipsSymlinksAndReusedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require Windows developer mode")
	}
	data, paths := historyScanFixture442(t)
	link := filepath.Join(t.TempDir(), "unsafe.mp4")
	if err := os.Symlink(paths["original"], link); err != nil {
		t.Fatal(err)
	}
	data.Recordings = append(data.Recordings,
		Record{ID: "symlink", Name: "tester", Platform: "twitch", Status: "done", Files: []Part{{Path: link}}},
		Record{ID: "alias", Name: "tester", Platform: "twitch", Status: "done", Files: []Part{{Path: paths["original"]}}},
	)
	items, _, err := historyHashCandidates(data)
	if err != nil || len(items) != 3 {
		t.Fatalf("unsafe paths included or duplicate path double-hashed: %d %v", len(items), err)
	}
	for _, item := range items {
		if item.ID == "symlink" || item.ID == "alias" {
			t.Fatalf("unsafe or reused path scanned: %+v", item)
		}
	}
}

func TestStreamerHistoryHTTPFiltersAndSHAJob(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("video%d", i)
		p := filepath.Join(root, id+".mp4")
		if err := os.WriteFile(p, bytes.Repeat([]byte("abc"), 2048), 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.addRecord(Record{ID: id, Platform: "twitch", Name: "tester", Status: "done", StartedAt: time.Now().UTC().Add(time.Duration(i) * 24 * time.Hour), Bytes: 6144, Files: []Part{{Path: p, Bytes: 6144}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{"?days=6", "?days=10", "?source=trash", "?match=unsafe"} {
		code, _ := requestLibrary44(t, srv.URL, "GET", "/api/streamer-history"+url, "")
		if code != 400 {
			t.Fatalf("invalid query %q accepted: %d", url, code)
		}
	}
	code, doc := requestLibrary44(t, srv.URL, "GET", "/api/streamer-history?source=captured&limit=1&offset=1", "")
	if code != 200 || doc["total_sessions"] != float64(2) || len(doc["sessions"].([]any)) != 1 {
		t.Fatalf("paginated history API: %d %+v", code, doc)
	}
	code, doc = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history/duplicates", "")
	if code != 200 || doc["running"] != false {
		t.Fatalf("scan endpoint before job: %d %+v", code, doc)
	}
	code, doc = requestLibrary44(t, srv.URL, "POST", "/api/streamer-history/duplicates", "")
	if code != 202 || doc["candidates"] != float64(2) {
		t.Fatalf("POST scan API: %d %+v", code, doc)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		code, doc = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history/duplicates", "")
		if code == 200 && doc["completed"] == true {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if doc["exact_groups"] != float64(1) {
		t.Fatalf("scan status: %d %+v", code, doc)
	}
	code, doc = requestLibrary44(t, srv.URL, "GET", "/api/streamer-history?match=exact_file", "")
	if code != 200 || doc["total_sessions"] != float64(1) {
		t.Fatalf("exact SHA match not visible in API: %d %+v", code, doc)
	}
	code, _ = requestLibrary44(t, srv.URL, "DELETE", "/api/streamer-history/duplicates", "")
	if code != 405 {
		t.Fatalf("unexpected mutation method: %d", code)
	}
}

func TestStreamerHistoryHardlinksAreNotIndependentCopies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hardlinks require filesystem privileges on some Windows environments")
	}
	data, paths := historyScanFixture442(t)
	alias := filepath.Join(t.TempDir(), "hardlink.mp4")
	if err := os.Link(paths["original"], alias); err != nil {
		t.Skipf("hardlinks unavailable: %v", err)
	}
	data.Recordings = append(data.Recordings, Record{ID: "physical-alias", Name: "tester", Platform: "twitch", Status: "done", Files: []Part{{Path: alias}}})
	items, _, err := historyHashCandidates(data)
	if err != nil || len(items) != 3 {
		t.Fatalf("hardlink counted as another file: %d %v", len(items), err)
	}
	scan := new(historyDuplicateScanner)
	if _, err = scan.begin(data); err != nil {
		t.Fatal(err)
	}
	waitHistoryScan442(t, scan)
	if scan.validFingerprints(data.Recordings)["physical-alias"] != "" {
		t.Fatal("a second path to the same inode cannot be another verified file")
	}
}

func TestStreamerHistorySHASeparatedByStreamer(t *testing.T) {
	data, _ := historyScanFixture442(t)
	// One file per streamer with the same digest must not be counted as a
	// duplicate group across different broadcasters.
	for i := range data.Recordings {
		data.Recordings[i].Name = fmt.Sprintf("streamer%d", i)
	}
	items, bytes, err := historyHashCandidates(data)
	if err != nil || len(items) != 0 || bytes != 0 {
		t.Fatalf("cross-streamer candidates: %v %+v", err, items)
	}
}

func TestStreamerHistoryMissingVODLoginDoesNotCreateFakeStreamer(t *testing.T) {
	data := DiskState{Recordings: []Record{
		{ID: "import1", Name: "Twitch", Platform: "twitch", ImportVODID: "12345"},
		{ID: "import2", Name: "Twitch", Platform: "twitch", ImportVODID: "98765"},
	}}
	got := buildStreamerHistory(data, "")
	if len(got.Streamers) != 2 || got.Streamers[0].Key == got.Streamers[1].Key {
		t.Fatalf("generic Twitch fallback falsely identifies one broadcaster: %+v", got)
	}
}
