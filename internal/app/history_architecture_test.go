package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigratesLegacyHistoryAndKeepsMoreThan400Records(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 435; i++ {
		rec := Record{ID: fmt.Sprintf("record-%03d", i), Name: "Streamer", Title: fmt.Sprintf("episode %d", i), Status: "done", StartedAt: time.Unix(int64(i), 0)}
		if err = st.addRecord(rec); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(st.read().Recordings); got != 435 {
		t.Fatalf("only %d of 435 records kept", got)
	}
	st, err = newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(st.read().Recordings); got != 435 {
		t.Fatalf("migration lost %d records", 435-got)
	}
	page, total := st.recordsPage(20, 400, "", "")
	if total != 435 || len(page) != 20 {
		t.Fatalf("page=%d total=%d", len(page), total)
	}
	target := st.read().Recordings[0]
	target.Title = "changed after restart"
	if err = st.updateRecord(target); err != nil {
		t.Fatal(err)
	}
	st, err = newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.read().Recordings[0].Title != target.Title {
		t.Fatal("updated history was not durable")
	}
}

func TestMigratesRealLegacyStateAndFiltersHistory(t *testing.T) {
	dir := t.TempDir()
	legacy := DiskState{Settings: defaultSettings(dir), Recordings: []Record{
		{ID: "one", Name: "Nelya", Title: "Genshin", Status: "done", StartedAt: time.Now().Add(-time.Hour)},
		{ID: "two", Name: "Alex", Title: "Just chatting", Status: "incomplete", StartedAt: time.Now()},
	}}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	result, total := st.recordsPage(10, 0, "genshin", "done")
	if total != 1 || len(result) != 1 || !strings.Contains(result[0].Title, "Genshin") {
		t.Fatalf("search: %+v %d", result, total)
	}
	files, err := os.ReadDir(filepath.Join(dir, "history"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("legacy records not migrated to independent durable files: %d", len(files))
	}
}
