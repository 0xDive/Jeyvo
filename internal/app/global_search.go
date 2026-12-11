package app

// Offline cross-record chat search. Independent, durable compressed inverted
// index: each archive is split into bounded 8k-message chunks. A query reads
// cached postings instead of rescanning the original JSONL archives. No CGO,
// database service, cloud account, or changes to capture files are required.
import (
	"bufio"
	"compress/gzip"
	"container/heap"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/httpapi"
)

const searchChunkSize = 8000

type searchRow struct {
	User string
	Text string
	At   float64
	Time time.Time
}
type searchChunk struct {
	Rows  []searchRow
	Terms map[string][]uint16
}
type searchManifest struct {
	Version   int       `json:"version"`
	Source    string    `json:"source"`
	Size      int64     `json:"size"`
	ModTime   int64     `json:"mod_time"`
	Count     int       `json:"count"`
	Chunks    []string  `json:"chunks"`
	IndexedAt time.Time `json:"indexed_at"`
}
type searchProgress struct {
	Running      bool   `json:"running"`
	Current      string `json:"current,omitempty"`
	Indexed      int    `json:"indexed"`
	MessageCount int    `json:"message_count"`
	Error        string `json:"error,omitempty"`
}
type searchService struct {
	mu       sync.Mutex
	progress searchProgress
}
type globalSearchResult struct {
	Kind      string    `json:"kind"`
	RecordID  string    `json:"record_id"`
	Streamer  string    `json:"streamer"`
	Title     string    `json:"title"`
	StartedAt time.Time `json:"started_at"`
	At        float64   `json:"at_seconds"`
	User      string    `json:"user,omitempty"`
	Text      string    `json:"text,omitempty"`
}

func searchWords(text string) []string {
	words := []string{}
	seen := map[string]bool{}
	for _, field := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if len(field) > 50 || len(field) < 2 || seen[field] {
			continue
		}
		seen[field] = true
		words = append(words, field)
		if len(words) == 30 {
			break
		}
	}
	return words
}
func searchPath(base, id string) string { return filepath.Join(base, id+".json") }
func validSearchID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func openSearchManifest(base string, rec Record) (searchManifest, error) {
	var man searchManifest
	if !validSearchID(rec.ID) {
		return man, errors.New("invalid id")
	}
	buf, err := os.ReadFile(searchPath(base, rec.ID))
	if err != nil {
		return man, err
	}
	if json.Unmarshal(buf, &man) != nil || man.Version != 1 || man.Source != rec.ChatFile || len(man.Chunks) > 100000 {
		return man, errors.New("invalid index manifest")
	}
	st, err := os.Lstat(rec.ChatFile)
	if err != nil {
		return man, err
	}
	if !st.Mode().IsRegular() || st.Size() != man.Size || st.ModTime().UnixNano() != man.ModTime {
		return man, errors.New("archive was modified")
	}
	return man, nil
}
func writeSearchChunk(path string, chunk searchChunk) error {
	// Build atomically in the same private index directory. Old search remains
	// visible until the manifest is committed after all chunks succeed.
	// Unique staging files survive an interrupted previous index attempt without
	// making every subsequent attempt fail with O_EXCL on a stale .pending.
	file, err := os.CreateTemp(filepath.Dir(path), ".search-chunk-*.pending")
	if err != nil {
		return err
	}
	tmp := file.Name()
	zipped := gzip.NewWriter(file)
	err = gob.NewEncoder(zipped).Encode(chunk)
	if e := zipped.Close(); err == nil {
		err = e
	}
	if e := file.Sync(); err == nil {
		err = e
	}
	if e := file.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
	}
	return err
}
func loadSearchChunk(path string) (searchChunk, error) {
	var chunk searchChunk
	stat, err := os.Lstat(path)
	if err != nil {
		return chunk, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 64<<20 {
		return chunk, errors.New("invalid chunk")
	}
	file, err := os.Open(path)
	if err != nil {
		return chunk, err
	}
	defer file.Close()
	zr, err := gzip.NewReader(io.LimitReader(file, 64<<20))
	if err != nil {
		return chunk, err
	}
	defer zr.Close()
	err = gob.NewDecoder(io.LimitReader(zr, 256<<20)).Decode(&chunk)
	if err != nil || len(chunk.Rows) > searchChunkSize {
		return searchChunk{}, errors.New("corrupt index")
	}
	return chunk, nil
}
func indexChatRecord(ctx context.Context, base string, rec Record) (int, error) {
	if !validSearchID(rec.ID) {
		return 0, errors.New("invalid id")
	}
	file, stat, err := openRegisteredChat(rec)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	if man, err := openSearchManifest(base, rec); err == nil {
		return man.Count, nil
	}
	if err = os.MkdirAll(base, 0700); err != nil {
		return 0, err
	}
	// Every rebuild gets its own immutable chunk namespace. Never overwrite a
	// file referenced by a committed manifest (including on Windows).
	revision := fmt.Sprintf("%d-%d-%d", stat.Size(), stat.ModTime().UnixNano(), time.Now().UnixNano())
	// Revision is generated from file metadata, never a user-supplied path.
	revision = strings.ReplaceAll(revision, "-", "_")
	reader := bufio.NewScanner(file)
	reader.Buffer(make([]byte, 64<<10), 512<<10)
	chunk := searchChunk{Rows: make([]searchRow, 0, searchChunkSize), Terms: map[string][]uint16{}}
	chunks := []string{}
	total := 0
	flush := func() error {
		if len(chunk.Rows) == 0 {
			return nil
		}
		name := fmt.Sprintf("%s_%s_%05d.gob.gz", rec.ID, revision, len(chunks))
		if err := writeSearchChunk(filepath.Join(base, name), chunk); err != nil {
			return err
		}
		chunks = append(chunks, name)
		chunk = searchChunk{Rows: make([]searchRow, 0, searchChunkSize), Terms: map[string][]uint16{}}
		return nil
	}
	for reader.Scan() {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		var msg TwitchChatMessage
		line := reader.Bytes()
		if json.Unmarshal(line, &msg) != nil || msg.User == "" || !finiteChatSecond(msg.AtSeconds) {
			continue
		}
		if len(msg.Text) > 10000 {
			msg.Text = msg.Text[:10000]
		}
		i := uint16(len(chunk.Rows))
		chunk.Rows = append(chunk.Rows, searchRow{User: msg.User, Text: msg.Text, At: msg.AtSeconds, Time: msg.Timestamp})
		for _, word := range searchWords(msg.Text + " " + msg.User) {
			chunk.Terms[word] = append(chunk.Terms[word], i)
		}
		total++
		if len(chunk.Rows) >= searchChunkSize {
			if err := flush(); err != nil {
				return 0, err
			}
		}
		if len(chunks) > 100000 {
			return 0, errors.New("too many index chunks")
		}
	}
	if err := reader.Err(); err != nil {
		return 0, err
	}
	if err := flush(); err != nil {
		return 0, err
	}
	// Abort if source changed mid-read. No stale manifest may be published.
	after, err := file.Stat()
	if err != nil || after.Size() != stat.Size() || !after.ModTime().Equal(stat.ModTime()) {
		return 0, errors.New("чат изменился во время индексации")
	}
	man := searchManifest{Version: 1, Source: rec.ChatFile, Size: stat.Size(), ModTime: stat.ModTime().UnixNano(), Count: total, Chunks: chunks, IndexedAt: time.Now().UTC()}
	raw, err := json.Marshal(man)
	if err != nil {
		return 0, err
	}
	if err = atomicfile.Write(searchPath(base, rec.ID), raw, 0600); err != nil {
		return 0, err
	}
	// Prior index chunks are removed only after new index manifest is durable.
	names := map[string]bool{}
	for _, name := range chunks {
		names[name] = true
	}
	existing, _ := os.ReadDir(base)
	for _, entry := range existing {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, rec.ID+"_") && strings.HasSuffix(name, ".gob.gz") && !names[name] {
			_ = os.Remove(filepath.Join(base, name))
		}
		// Staging files from terminated runs are never part of a committed
		// manifest. Remove only stale regular files in this private directory.
		if !entry.IsDir() && strings.HasPrefix(name, ".search-chunk-") && strings.HasSuffix(name, ".pending") {
			if info, e := entry.Info(); e == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > 2*time.Hour {
				_ = os.Remove(filepath.Join(base, name))
			}
		}
	}
	return total, nil
}
func (a *API) searchDirectory() string {
	return filepath.Join(filepath.Dir(a.store.file), "chat-search")
}
func (a *API) globalSearchStatus() map[string]any {
	a.searchService.mu.Lock()
	progress := a.searchService.progress
	a.searchService.mu.Unlock()
	records := a.store.read().Recordings
	complete, stale, archives, total := 0, 0, 0, 0
	base := a.searchDirectory()
	for _, rec := range records {
		if rec.ChatFile == "" || rec.Status == "recording" || !savedChatExists(rec) {
			continue
		}
		archives++
		if man, err := openSearchManifest(base, rec); err == nil {
			complete++
			total += man.Count
		} else {
			stale++
		}
	}
	return map[string]any{"archives": archives, "ready": complete, "stale": stale, "messages": total, "progress": progress}
}
func (a *API) startSearchIndex() bool {
	a.searchService.mu.Lock()
	if a.searchService.progress.Running {
		a.searchService.mu.Unlock()
		return false
	}
	a.searchService.progress = searchProgress{Running: true}
	a.searchService.mu.Unlock()
	records := a.store.read().Recordings
	base := a.searchDirectory()
	go func() {
		root := context.Background()
		if a.manager != nil && a.manager.root != nil {
			root = a.manager.root
		}
		ctx, cancel := context.WithTimeout(root, 2*time.Hour)
		defer cancel()
		for _, rec := range records {
			if ctx.Err() != nil {
				break
			}
			if rec.ChatFile == "" || !savedChatExists(rec) || rec.Status == "recording" {
				continue
			}
			if _, err := openSearchManifest(base, rec); err == nil {
				continue
			}
			a.searchService.mu.Lock()
			a.searchService.progress.Current = rec.Name
			a.searchService.mu.Unlock()
			count, err := indexChatRecord(ctx, base, rec)
			a.searchService.mu.Lock()
			if err != nil {
				a.searchService.progress.Error = fmt.Sprintf("%s: %s", rec.Name, shortError(err))
			} else {
				a.searchService.progress.Indexed++
				a.searchService.progress.MessageCount += count
			}
			a.searchService.mu.Unlock()
		}
		a.searchService.mu.Lock()
		a.searchService.progress.Running = false
		a.searchService.progress.Current = ""
		a.searchService.mu.Unlock()
	}()
	return true
}

// Search results are ranked by recording date, then by position within the
// recording. A bounded worst-first heap keeps pagination memory predictable
// even for a phrase appearing hundreds of thousands of times.
func betterSearchResult(a, b globalSearchResult) bool {
	if !a.StartedAt.Equal(b.StartedAt) {
		return a.StartedAt.After(b.StartedAt)
	}
	if a.At != b.At {
		return a.At > b.At
	}
	if a.RecordID != b.RecordID {
		return a.RecordID < b.RecordID
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.User != b.User {
		return a.User < b.User
	}
	return a.Text < b.Text
}

type searchResultHeap []globalSearchResult

func (h searchResultHeap) Len() int           { return len(h) }
func (h searchResultHeap) Less(i, j int) bool { return betterSearchResult(h[j], h[i]) }
func (h searchResultHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *searchResultHeap) Push(v any)        { *h = append(*h, v.(globalSearchResult)) }
func (h *searchResultHeap) Pop() any {
	old := *h
	v := old[len(old)-1]
	*h = old[:len(old)-1]
	return v
}

type searchTopPage struct {
	rows  searchResultHeap
	max   int
	count int
}

func (p *searchTopPage) add(row globalSearchResult) {
	p.count++
	if len(p.rows) < p.max {
		heap.Push(&p.rows, row)
	} else if p.max > 0 && betterSearchResult(row, p.rows[0]) {
		p.rows[0] = row
		heap.Fix(&p.rows, 0)
	}
}
func (p *searchTopPage) page(offset, limit int) []globalSearchResult {
	sort.Slice(p.rows, func(i, j int) bool { return betterSearchResult(p.rows[i], p.rows[j]) })
	if offset >= len(p.rows) {
		return []globalSearchResult{}
	}
	end := offset + limit
	if end > len(p.rows) {
		end = len(p.rows)
	}
	return p.rows[offset:end]
}
func matchSearchRow(row searchRow, words []string, q, user string, exact bool) bool {
	if user != "" && !strings.Contains(strings.ToLower(row.User), user) {
		return false
	}
	if q == "" {
		return true
	}
	hay := strings.ToLower(row.Text + " " + row.User)
	if strings.Contains(hay, q) {
		return true
	}
	if exact {
		return false
	}
	for _, word := range words {
		if !strings.Contains(hay, word) {
			return false
		}
	}
	return len(words) > 0
}

// Match against the postings without assuming users entered complete words:
// 'рей' must also find 'рейд'. The older implementation only checked exact
// tokens, even though the final filter claimed to support substrings.
func visitSearchChunk(chunk searchChunk, words []string, q, user string, rec Record, exact bool, visit func(searchRow)) {
	var candidates []bool
	if len(words) > 0 {
		for _, word := range words {
			matching := make([]bool, len(chunk.Rows))
			hits := 0
			for term, indices := range chunk.Terms {
				if !strings.Contains(term, word) {
					continue
				}
				for _, index := range indices {
					if int(index) < len(matching) && !matching[index] {
						matching[index] = true
						hits++
					}
				}
			}
			if hits == 0 {
				return
			}
			if candidates == nil {
				candidates = matching
			} else {
				for i := range candidates {
					candidates[i] = candidates[i] && matching[i]
				}
			}
		}
	}
	for i, row := range chunk.Rows {
		if candidates != nil && !candidates[i] {
			continue
		}
		if matchSearchRow(row, words, q, user, exact) {
			visit(row)
		}
	}
}
func searchChatChunk(chunk searchChunk, words []string, q, user string, rec Record) []globalSearchResult {
	found := []globalSearchResult{}
	visitSearchChunk(chunk, words, q, user, rec, false, func(row searchRow) {
		found = append(found, globalSearchResult{Kind: "chat", RecordID: rec.ID, Streamer: rec.Name, Title: rec.Title, StartedAt: rec.StartedAt, At: row.At, User: row.User, Text: row.Text})
	})
	return found
}
func inSearchDate(t, from, to time.Time) bool {
	if t.IsZero() {
		return from.IsZero() && to.IsZero()
	}
	return (from.IsZero() || !t.Before(from)) && (to.IsZero() || t.Before(to))
}
func (a *API) queryGlobalSearch(q, streamer, user string, days, offset, limit int, from, to time.Time, exact bool) (map[string]any, error) {
	records := a.store.read().Recordings
	q = strings.ToLower(strings.TrimSpace(q))
	// A pair of quote marks is an intuitive way to request an exact phrase.
	if strings.HasPrefix(q, "\"") && strings.HasSuffix(q, "\"") && len(q) >= 2 {
		q, exact = strings.TrimSpace(strings.Trim(q, "\"")), true
	}
	streamer = strings.ToLower(strings.TrimSpace(streamer))
	user = strings.ToLower(strings.TrimSpace(user))
	if q == "" && streamer == "" && user == "" {
		return nil, errors.New("Укажите слово, стримера или пользователя")
	}
	words := searchWords(q)
	top := &searchTopPage{max: offset + limit, rows: searchResultHeap{}}
	heap.Init(&top.rows)
	ready, unindexed := 0, 0
	if from.IsZero() && to.IsZero() && days > 0 {
		from = time.Now().AddDate(0, 0, -days)
	}
	base := a.searchDirectory()
	for _, rec := range records {
		if streamer != "" && !strings.Contains(strings.ToLower(rec.Name+" "+rec.TwitchLogin+" "+rec.ImportChannelLogin), streamer) {
			continue
		}
		// An overnight capture may start before the requested period and still
		// contain messages inside it. Only skip it if its known end precedes it.
		if !from.IsZero() && rec.EndedAt != nil && rec.EndedAt.Before(from) {
			continue
		}
		if !to.IsZero() && !rec.StartedAt.IsZero() && !rec.StartedAt.Before(to) {
			continue
		}
		if user == "" && (q == "" || strings.Contains(strings.ToLower(rec.Title+" "+rec.Name+" "+rec.ID+" "+rec.ImportVODID), q)) && inSearchDate(rec.StartedAt, from, to) {
			top.add(globalSearchResult{Kind: "recording", RecordID: rec.ID, Streamer: rec.Name, Title: rec.Title, StartedAt: rec.StartedAt})
		}
		if rec.Status == "recording" || !savedChatExists(rec) {
			continue
		}
		man, err := openSearchManifest(base, rec)
		if err != nil {
			unindexed++
			continue
		}
		ready++
		for _, name := range man.Chunks {
			if !strings.HasPrefix(name, rec.ID+"_") || strings.Contains(name, "..") || filepath.Base(name) != name {
				return nil, errors.New("invalid search manifest")
			}
			chunk, err := loadSearchChunk(filepath.Join(base, name))
			if err != nil {
				return nil, fmt.Errorf("Повреждён локальный индекс записи %s: %w", rec.ID, err)
			}
			visitSearchChunk(chunk, words, q, user, rec, exact, func(row searchRow) {
				when := row.Time
				if when.IsZero() && !rec.StartedAt.IsZero() {
					when = rec.StartedAt.Add(time.Duration(row.At * float64(time.Second)))
				}
				if !inSearchDate(when, from, to) {
					return
				}
				top.add(globalSearchResult{Kind: "chat", RecordID: rec.ID, Streamer: rec.Name, Title: rec.Title, StartedAt: rec.StartedAt, At: row.At, User: row.User, Text: row.Text})
			})
		}
	}
	return map[string]any{"total": top.count, "results": top.page(offset, limit), "indexed_archives": ready, "unindexed_archives": unindexed}, nil
}

// Return midnight boundaries in the server's local timezone; the upper date
// is inclusive in the UI but exclusive internally, including on DST changes.
func parseSearchDate(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	if len(raw) != 10 {
		return time.Time{}, errors.New("Неверная дата, нужен YYYY-MM-DD")
	}
	date, err := time.ParseInLocation("2006-01-02", raw, time.Local)
	if err != nil || date.Format("2006-01-02") != raw {
		return time.Time{}, errors.New("Неверная дата, нужен YYYY-MM-DD")
	}
	return date, nil
}
func (a *API) handleGlobalSearch(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/search/status":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		httpapi.WriteJSON(w, 200, a.globalSearchStatus())
		return true
	case "/api/search/index":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		if body, err := httpapi.DecodePatch(r); err != nil || len(body) != 0 {
			httpapi.WriteError(w, 400, "Передайте пустой объект")
			return true
		}
		if !a.startSearchIndex() {
			httpapi.WriteError(w, 409, "Индексация уже выполняется")
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"started": true})
		return true
	case "/api/search":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		q := r.URL.Query()
		if len(q.Get("q")) > 120 || len(q.Get("streamer")) > 90 || len(q.Get("user")) > 60 {
			httpapi.WriteError(w, 400, "Слишком длинный запрос")
			return true
		}
		limit, err := boundedQueryInt(q.Get("limit"), 50, 1, 100)
		if err != nil {
			httpapi.WriteError(w, 400, "Неверный limit")
			return true
		}
		offset, err := boundedQueryInt(q.Get("offset"), 0, 0, 5000)
		if err != nil {
			httpapi.WriteError(w, 400, "Неверный offset")
			return true
		}
		days, err := boundedQueryInt(q.Get("days"), 0, 0, 3650)
		if err != nil {
			httpapi.WriteError(w, 400, "Неверный days")
			return true
		}
		if strings.TrimSpace(q.Get("q")+q.Get("streamer")+q.Get("user")) == "" {
			httpapi.WriteError(w, 400, "Укажите слово, стримера или пользователя")
			return true
		}
		from, err := parseSearchDate(q.Get("from"))
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		to, err := parseSearchDate(q.Get("to"))
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if !to.IsZero() {
			to = to.AddDate(0, 0, 1)
		}
		if !from.IsZero() && !to.IsZero() && !from.Before(to) {
			httpapi.WriteError(w, 400, "Дата окончания раньше даты начала")
			return true
		}
		if q.Get("exact") != "" && q.Get("exact") != "1" {
			httpapi.WriteError(w, 400, "Неверный параметр exact")
			return true
		}
		data, err := a.queryGlobalSearch(q.Get("q"), q.Get("streamer"), q.Get("user"), days, offset, limit, from, to, q.Get("exact") == "1")
		if err != nil {
			httpapi.WriteError(w, 503, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, data)
		return true
	}
	return false
}
