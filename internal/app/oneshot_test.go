package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOneShotChatPeaksHaveGroundedTimes(t *testing.T) {
	rows := []ChatActivityPoint{}
	for i := 0; i < 17; i++ {
		count := 5
		if i == 5 {
			count = 65
		}
		if i == 12 {
			count = 85
		}
		rows = append(rows, ChatActivityPoint{AtSeconds: i * 60, Messages: count})
	}
	peaks := chatMoments(rows, 60)
	if len(peaks) != 2 || peaks[0].At != 330 || peaks[1].At != 750 {
		t.Fatalf("unexpected moments: %+v", peaks)
	}
	if len(chatMoments([]ChatActivityPoint{{AtSeconds: 0, Messages: 1}}, 60)) != 0 {
		t.Fatal("tiny chat must not create fabricated peaks")
	}
}
func TestOneShotDVRSelectsRecentUnmodifiedParts(t *testing.T) {
	folder := t.TempDir()
	rec := Record{DurationSeconds: 3000}
	for i := 0; i < 5; i++ {
		name := filepath.Join(folder, "part-000"+string(rune('1'+i))+".ts.part")
		content := make([]byte, 120000)
		if err := os.WriteFile(name, content, 0600); err != nil {
			t.Fatal(err)
		}
		rec.Files = append(rec.Files, Part{Path: name, Bytes: int64(len(content)), Duration: 600})
	}
	selected, start, bytes := dvrInputParts(rec)
	if len(selected) != 2 || start != 1800 || bytes != 240000 {
		t.Fatalf("parts=%v, start=%v, bytes=%d", len(selected), start, bytes)
	}
	manifest, err := dvrConcatFile(selected)
	if err != nil || !strings.HasPrefix(string(manifest), "ffconcat version 1.0\n") {
		t.Fatalf("bad manifest: %v", err)
	}
	for _, p := range selected {
		if f, e := os.Stat(p.Path); e != nil || f.Size() != 120000 {
			t.Fatal("DVR modified a recording part")
		}
	}
}
func TestOneShotClipAndURLValidation(t *testing.T) {
	for _, req := range []clipRequest{{At: math.NaN(), Before: 30, After: 30}, {At: 40, Before: 0, After: 30}, {At: 1000, Before: 30, After: 30}, {At: 40, Before: 301, After: 30}} {
		if validClip(req, 100) {
			t.Fatalf("invalid clip accepted: %+v", req)
		}
	}
	if !validClip(clipRequest{At: 50, Before: 30, After: 30}, 100) {
		t.Fatal("normal clip rejected")
	}
	if _, err := parseCatalogThumbnailURL("https://evil.invalid/test"); err == nil {
		t.Fatal("remote thumbnail origin accepted")
	}
	if _, err := parseCatalogThumbnailURL("http://static-cdn.jtvnw.net/foo"); err == nil {
		t.Fatal("HTTP thumbnail accepted")
	}
	if _, err := parseCatalogThumbnailURL("https://static-cdn.jtvnw.net/foo"); err != nil {
		t.Fatal(err)
	}
}
func TestOneShotSearchChunkDurableAndUnicode(t *testing.T) {
	dir := t.TempDir()
	rec := Record{ID: "record123", OutputStem: filepath.Join(dir, "test"), Name: "streamer"}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	msgs := []TwitchChatMessage{{User: "tester", Text: "Привет рейд", AtSeconds: 18, Timestamp: time.Now().UTC()}, {User: "viewer", Text: "GG wp", AtSeconds: 62, Timestamp: time.Now().UTC()}}
	f, err := os.Create(rec.ChatFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		buf, e := json.Marshal(msg)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = f.Write(append(buf, '\n'))
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "index")
	count, err := indexChatRecord(context.Background(), base, rec)
	if err != nil || count != 2 {
		t.Fatalf("index count=%d err=%v", count, err)
	}
	manifest, err := openSearchManifest(base, rec)
	if err != nil || len(manifest.Chunks) != 1 {
		t.Fatalf("manifest=%+v err=%v", manifest, err)
	}
	chunk, err := loadSearchChunk(filepath.Join(base, manifest.Chunks[0]))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Rows) != 2 || len(chunk.Terms["рейд"]) != 1 {
		t.Fatalf("missing unicode postings %+v", chunk.Terms)
	}
	result := searchChatChunk(chunk, searchWords("рейд"), "рейд", "", rec)
	if len(result) != 1 || result[0].At != 18 || result[0].User != "tester" {
		t.Fatalf("search wrong: %+v", result)
	}
	// Record changed: old index must not falsely satisfy a freshness check.
	time.Sleep(2 * time.Millisecond)
	if err = os.WriteFile(rec.ChatFile, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openSearchManifest(base, rec); err == nil {
		t.Fatal("stale index accepted")
	}
}

func TestOneShotMetaValidation(t *testing.T) {
	for _, bad := range []libraryMeta{
		{Folder: "../archive"},
		{Folder: "path\\outside"},
		{Tags: []string{"raid", "Raid"}},
		{Tags: []string{""}},
		{Tags: []string{strings.Repeat("a", 25)}},
	} {
		if validateMeta(bad) == nil {
			t.Fatalf("invalid meta accepted: %#v", bad)
		}
	}
	if validateMeta(libraryMeta{Favorite: true, Folder: "Турниры", Tags: []string{"первый раунд", "рейд"}}) != nil {
		t.Fatal("valid meta rejected")
	}
}

func TestOneShotMetaBrowseServerSidePaging(t *testing.T) {
	st, _, srv, _ := deleteFixture(t)
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("meta-%d", i)
		if err := st.addRecord(Record{ID: id, Name: "stintik", Title: "Tournament", StartedAt: time.Now().Add(time.Duration(i) * time.Minute), Status: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"meta-1", "meta-3", "meta-5"} {
		code, data := requestLibrary44(t, srv.URL, "PUT", "/api/library-meta/"+id, `{"favorite":true,"folder":"Турниры","tags":["рейд"]}`)
		if code != 200 {
			t.Fatalf("save metadata: %d %#v", code, data)
		}
	}
	code, data := requestLibrary44(t, srv.URL, "GET", "/api/library-meta/browse?favorite=1&folder=%D0%A2%D1%83%D1%80%D0%BD%D0%B8%D1%80%D1%8B&tag=%D1%80%D0%B5%D0%B9%D0%B4&limit=2&offset=1", "")
	if code != 200 || data["total"] != float64(3) || len(data["records"].([]any)) != 2 {
		t.Fatalf("metadata browse paging: %d %#v", code, data)
	}
	code, data = requestLibrary44(t, srv.URL, "GET", "/api/library-meta", "")
	if code != 200 || len(data["favorites"].([]any)) != 3 || len(data["recent_favorites"].([]any)) != 3 {
		t.Fatalf("meta list: %d %#v", code, data)
	}
}
