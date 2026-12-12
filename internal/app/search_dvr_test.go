package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSearchSubstringsAndQuotedPhrases(t *testing.T) {
	rec := Record{ID: "s1", Name: "stintik"}
	chunk := searchChunk{Rows: []searchRow{
		{User: "viewer", Text: "Большой рейд сегодня", At: 22},
		{User: "viewer", Text: "Сегодня какой-то рейдинг", At: 31},
		{User: "viewer", Text: "Пошёл сильный рейд", At: 41},
		{User: "another", Text: "завтра рейд сегодня", At: 42},
	}, Terms: map[string][]uint16{}}
	for i, row := range chunk.Rows {
		for _, word := range searchWords(row.Text + " " + row.User) {
			chunk.Terms[word] = append(chunk.Terms[word], uint16(i))
		}
	}
	// All three variants contain the fragment, even if none is an exact token.
	matches := searchChatChunk(chunk, searchWords("рей"), "рей", "", rec)
	if len(matches) != 4 {
		t.Fatalf("substring search missed records: %+v", matches)
	}
	matches = searchChatChunk(chunk, searchWords("рейд сегодня"), "рейд сегодня", "", rec)
	if len(matches) != 3 {
		t.Fatalf("two-term search mismatched: %+v", matches)
	}
	exact := 0
	visitSearchChunk(chunk, searchWords("рейд сегодня"), "рейд сегодня", "", rec, true, func(_ searchRow) { exact++ })
	if exact != 2 {
		t.Fatalf("exact phrase matched %d, want 2", exact)
	}
	matches = searchChatChunk(chunk, searchWords("рей"), "рей", "another", rec)
	if len(matches) != 1 {
		t.Fatalf("user filter mismatch: %+v", matches)
	}
}

func TestSearchBoundedRankingAndPaging(t *testing.T) {
	top := &searchTopPage{max: 5100}
	// A frequent chat phrase must not cause HTTP 503 or an unbounded result slice.
	start := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 34000; i++ {
		top.add(globalSearchResult{RecordID: "record", StartedAt: start, At: float64(i), Text: "рейд"})
	}
	if top.count != 34000 || len(top.rows) != 5100 {
		t.Fatalf("pagination exceeded memory budget: count=%d kept=%d", top.count, len(top.rows))
	}
	page := top.page(5000, 100)
	if len(page) != 100 || page[0].At != 28999 || page[99].At != 28900 {
		t.Fatalf("incorrect page boundaries: %+v", page)
	}
}

func TestSearchExactDatesAndValidation(t *testing.T) {
	from, err := parseSearchDate("2026-10-01")
	if err != nil {
		t.Fatal(err)
	}
	last, err := parseSearchDate("2026-10-31")
	if err != nil {
		t.Fatal(err)
	}
	end := last.AddDate(0, 0, 1)
	if !inSearchDate(from, from, end) || !inSearchDate(last.Add(23*time.Hour), from, end) || inSearchDate(end, from, end) || inSearchDate(from.Add(-time.Second), from, end) {
		t.Fatal("inclusive day range broken")
	}
	for _, bad := range []string{"1.10.2026", "2026-02-30", "2026-1-01", "2026-13-01", "../../../"} {
		if _, err := parseSearchDate(bad); err == nil {
			t.Errorf("accepted invalid date %q", bad)
		}
	}
}

func TestDVRCaptureFileGrowthTriggersRefresh(t *testing.T) {
	name := filepath.Join(t.TempDir(), "part-0001.ts.part")
	if err := os.WriteFile(name, make([]byte, 105000), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{DurationSeconds: 100, Files: []Part{{Path: name, Bytes: 1000, Duration: 100}}}
	selected, _, before := dvrInputParts(rec)
	if before != 105000 || selected[0].Bytes != before {
		t.Fatalf("actual length ignored: %d %+v", before, selected)
	}
	if err := os.WriteFile(name, make([]byte, 190000), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, after := dvrInputParts(rec)
	if after <= before {
		t.Fatalf("DVR failed to detect growth: %d <= %d", after, before)
	}
}

func TestDVROnlyPrunesOldGeneratedOrphans(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string, old bool) string {
		t.Helper()
		f, err := os.CreateTemp(dir, "jv-dvr-"+name+"-*.mp4")
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte("sample"))
		f.Close()
		if old {
			past := time.Now().Add(-4 * time.Hour)
			if err := os.Chtimes(f.Name(), past, past); err != nil {
				t.Fatal(err)
			}
		}
		return f.Name()
	}
	stale := touch("rec", true)
	// Go CreateTemp decimal suffixes have variable width, including a single digit.
	shortSuffix := filepath.Join(dir, "jv-dvr-rec-3.mp4")
	if err := os.WriteFile(shortSuffix, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	pastShort := time.Now().Add(-4 * time.Hour)
	if err := os.Chtimes(shortSuffix, pastShort, pastShort); err != nil {
		t.Fatal(err)
	}
	kept := touch("rec2", true)
	recent := touch("rec3", false)
	userFile := filepath.Join(dir, "my-original.mp4")
	os.WriteFile(userFile, []byte("original"), 0600)
	past := time.Now().Add(-4 * time.Hour)
	os.Chtimes(userFile, past, past)
	link := filepath.Join(dir, "jv-dvr-rec4-123456789.mp4")
	if err := os.Symlink(userFile, link); err != nil {
		t.Log("symlinks unavailable:", err)
	}
	got := pruneOrphanDVRSnapshots(dir, map[string]bool{kept: true}, time.Now().Add(-2*time.Hour))
	if got != 2 {
		t.Fatalf("removed %d, wanted exactly two orphans", got)
	}
	if _, err := os.Stat(shortSuffix); !os.IsNotExist(err) {
		t.Errorf("short-suffix orphan retained: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("orphan retained: %v", err)
	}
	for _, path := range []string{kept, recent, userFile} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("unexpected deletion %q: %v", path, err)
		}
	}
	if n, size := dvrCacheSize(dir); n != 2 || size != 12 {
		t.Fatalf("unexpected cache inventory: %d files, %d bytes", n, size)
	}
}

func TestSearchIndexedChatHTTPDateRange(t *testing.T) {
	store, _, server, _ := deleteFixture(t)
	base := t.TempDir()
	rec := Record{ID: "search451", Name: "stintik", Platform: "twitch", Status: "done", OutputStem: filepath.Join(base, "broadcast"), Title: "October stream", StartedAt: time.Date(2026, 9, 30, 22, 30, 0, 0, time.Local)}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	f, err := os.Create(rec.ChatFile)
	if err != nil {
		t.Fatal(err)
	}
	for i, stamp := range []string{"2026-09-30T22:45:00", "2026-10-01T00:15:00", "2026-10-02T00:15:00"} {
		at, _ := time.ParseInLocation("2006-01-02T15:04:05", stamp, time.Local)
		data, _ := json.Marshal(TwitchChatMessage{User: "viewer", Text: fmt.Sprintf("рейд %d", i), AtSeconds: float64(50 + i*3600), Timestamp: at})
		if _, err = f.Write(append(data, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(filepath.Dir(store.file), "chat-search")
	if _, err := indexChatRecord(context.Background(), idx, rec); err != nil {
		t.Fatal(err)
	}
	code, reply := requestLibrary44(t, server.URL, "GET", "/api/search?q=%D1%80%D0%B5%D0%B9&streamer=stintik&from=2026-10-01&to=2026-10-01", "")
	if code != 200 {
		t.Fatalf("search failed: %d %+v", code, reply)
	}
	if reply["total"] != float64(1) {
		t.Fatalf("expected 1 October 1 chat message, got %+v", reply)
	}
	code, reply = requestLibrary44(t, server.URL, "GET", "/api/search?q=%D1%80%D0%B5%D0%B9&from=2026-10-02&to=2026-10-01", "")
	if code != 400 || !strings.Contains(fmt.Sprint(reply["error"]), "Дата") {
		t.Fatalf("invalid date range accepted: %d %+v", code, reply)
	}
}

func TestDVRHTTPPruneLeavesOriginalsUntouched(t *testing.T) {
	store, _, server, _ := deleteFixture(t)
	dir := filepath.Join(filepath.Dir(store.file), "dvr-cache")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cache, err := os.CreateTemp(dir, "jv-dvr-streamer-*.mp4")
	if err != nil {
		t.Fatal(err)
	}
	cache.Write([]byte("old temp"))
	cache.Close()
	past := time.Now().Add(-4 * time.Hour)
	if err := os.Chtimes(cache.Name(), past, past); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(dir, "valuable-stream.mp4")
	if err := os.WriteFile(original, []byte("KEEP"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(original, past, past); err != nil {
		t.Fatal(err)
	}
	code, reply := requestLibrary44(t, server.URL, "GET", "/api/storage/forecast", "")
	if code != 200 || reply["dvr_cache_files"] != float64(1) {
		t.Fatalf("bad DVR inventory: %d %+v", code, reply)
	}
	code, reply = requestLibrary44(t, server.URL, "POST", "/api/storage/dvr-cache/prune", `{}`)
	if code != 200 || reply["removed_files"] != float64(1) {
		t.Fatalf("DVR cleanup: %d %+v", code, reply)
	}
	if _, err := os.Stat(cache.Name()); !os.IsNotExist(err) {
		t.Fatalf("cache orphan still exists: %v", err)
	}
	if b, err := os.ReadFile(original); err != nil || string(b) != "KEEP" {
		t.Fatalf("original changed: %q %v", b, err)
	}
}

func TestSearchInterruptedIndexCanRebuildWithoutOverwriting(t *testing.T) {
	dir := t.TempDir()
	rec := Record{ID: "resumable", Name: "stintik", OutputStem: filepath.Join(dir, "stream")}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	msg, _ := json.Marshal(TwitchChatMessage{User: "viewer", Text: "найден рейд", AtSeconds: 5, Timestamp: time.Now().UTC()})
	if err := os.WriteFile(rec.ChatFile, append(msg, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "chat-search")
	if _, err := indexChatRecord(context.Background(), base, rec); err != nil {
		t.Fatal(err)
	}
	before, err := openSearchManifest(base, rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(searchPath(base, rec.ID)); err != nil {
		t.Fatal(err)
	}
	// A dead process left a .pending file and a chunk with the same media revision.
	if err := os.WriteFile(filepath.Join(base, ".search-chunk-dead.pending"), []byte("abandoned"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := indexChatRecord(context.Background(), base, rec); err != nil {
		t.Fatalf("index blocked by incomplete prior run: %v", err)
	}
	after, err := openSearchManifest(base, rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Chunks) != 1 || len(after.Chunks) != 1 || before.Chunks[0] == after.Chunks[0] {
		t.Fatalf("staging namespace reused: %v -> %v", before.Chunks, after.Chunks)
	}
	if _, err := os.Stat(filepath.Join(base, after.Chunks[0])); err != nil {
		t.Fatalf("new chunks unavailable: %v", err)
	}
}
