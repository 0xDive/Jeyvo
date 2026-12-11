package app

// Optional, bounded SHA-256 scan of completed, single-file media. File bytes
// are never modified and a scan never runs as part of a history GET request.
// Only separate, regular files are considered. A changed file invalidates a
// cached match automatically (size, modification time, file identity).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

const (
	maxHistoryHashFiles = 256
	maxHistoryHashBytes = int64(200) << 30 // explicit bounded manual check
)

type historyFileFingerprint struct {
	Streamer string
	Path     string
	Size     int64
	Modified time.Time
	FileInfo os.FileInfo
	SHA256   string
}

type historyDuplicateStatus struct {
	Running      bool      `json:"running"`
	Completed    bool      `json:"completed"`
	Candidates   int       `json:"candidates"`
	Scanned      int       `json:"scanned"`
	ExactGroups  int       `json:"exact_groups"`
	Skipped      int       `json:"skipped"`
	TotalBytes   int64     `json:"total_bytes"`
	ScannedBytes int64     `json:"scanned_bytes"`
	CheckedAt    time.Time `json:"checked_at,omitempty"`
	Error        string    `json:"error,omitempty"`
}

type historyHashCandidate struct {
	ID, Streamer, Path string
	Size               int64
	Modified           time.Time
	FileInfo           os.FileInfo
}

type historyDuplicateScanner struct {
	mu           sync.Mutex
	status       historyDuplicateStatus
	fingerprints map[string]historyFileFingerprint
}

func historyCandidate(rec Record, channels map[string]Channel) (historyHashCandidate, bool) {
	if rec.Status != "done" || rec.RecoveryPartial || len(rec.Files) != 1 || rec.Files[0].Path == "" {
		return historyHashCandidate{}, false
	}
	p := filepath.Clean(rec.Files[0].Path)
	if !filepath.IsAbs(p) { // do not inspect paths relative to server CWD
		return historyHashCandidate{}, false
	}
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 ||
		(rec.Files[0].Bytes > 0 && st.Size() != rec.Files[0].Bytes) {
		return historyHashCandidate{}, false
	}
	key, _, _ := historyStreamerKey(rec, channels)
	return historyHashCandidate{ID: rec.ID, Streamer: key, Path: p, Size: st.Size(), Modified: st.ModTime(), FileInfo: st}, true
}

func historyHashCandidates(data DiskState) ([]historyHashCandidate, int64, error) {
	channels := make(map[string]Channel, len(data.Channels))
	for _, ch := range data.Channels {
		channels[ch.ID] = ch
	}
	byGroup := make(map[string][]historyHashCandidate)
	for _, rec := range data.Recordings {
		if c, ok := historyCandidate(rec, channels); ok {
			group := c.Streamer + "\x00" + strconv.FormatInt(c.Size, 10)
			byGroup[group] = append(byGroup[group], c)
		}
	}
	var items []historyHashCandidate
	var bytes int64
	for _, group := range byGroup {
		// Different recording IDs, paths and hardlinks can all refer to one
		// physical inode. Only distinct physical files prove a duplicate.
		unique := make([]historyHashCandidate, 0, len(group))
		for _, c := range group {
			alreadySeen := false
			for _, previous := range unique {
				if os.SameFile(c.FileInfo, previous.FileInfo) {
					alreadySeen = true
					break
				}
			}
			if !alreadySeen {
				unique = append(unique, c)
			}
		}
		if len(unique) < 2 {
			continue
		}
		for _, c := range unique {
			if len(items) >= maxHistoryHashFiles || bytes > maxHistoryHashBytes-c.Size {
				return nil, 0, fmt.Errorf("Слишком много кандидатов: максимум %d файлов / 200 ГиБ за один поиск. Сузьте медиатеку перед проверкой", maxHistoryHashFiles)
			}
			items = append(items, c)
			bytes += c.Size
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, bytes, nil
}

func hashHistoryMedia(ctx context.Context, c historyHashCandidate, progress func(int64)) (historyFileFingerprint, error) {
	f, err := os.Open(c.Path)
	if err != nil {
		return historyFileFingerprint{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, c.FileInfo) || st.Size() != c.Size || !st.ModTime().Equal(c.Modified) {
		return historyFileFingerprint{}, errors.New("файл изменён до начала расчёта")
	}
	hash := sha256.New()
	buf := make([]byte, 2<<20)
	for {
		if err := ctx.Err(); err != nil {
			return historyFileFingerprint{}, err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			_, _ = hash.Write(buf[:n])
			progress(int64(n))
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return historyFileFingerprint{}, readErr
		}
	}
	after, err := os.Lstat(c.Path)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(after, c.FileInfo) || after.Size() != c.Size || !after.ModTime().Equal(c.Modified) {
		return historyFileFingerprint{}, errors.New("файл изменился во время расчёта")
	}
	return historyFileFingerprint{Streamer: c.Streamer, Path: c.Path, Size: c.Size, Modified: c.Modified, FileInfo: after, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (d *historyDuplicateScanner) begin(data DiskState) (historyDuplicateStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.status.Running {
		return d.status, errors.New("Поиск дублей уже выполняется")
	}
	items, bytes, err := historyHashCandidates(data)
	if err != nil {
		return d.status, err
	}
	d.fingerprints = nil // previous results must not leak into a new scan
	d.status = historyDuplicateStatus{Running: len(items) > 0, Completed: len(items) == 0, Candidates: len(items), TotalBytes: bytes}
	if len(items) == 0 {
		d.status.CheckedAt = time.Now().UTC()
		return d.status, nil
	}
	go d.run(items)
	return d.status, nil
}

func (d *historyDuplicateScanner) run(items []historyHashCandidate) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	found := make(map[string]historyFileFingerprint)
	for _, c := range items {
		fingerprint, err := hashHistoryMedia(ctx, c, func(n int64) {
			d.mu.Lock()
			d.status.ScannedBytes += n
			d.mu.Unlock()
		})
		d.mu.Lock()
		if err != nil {
			d.status.Skipped++
			if ctx.Err() != nil {
				d.status.Error = "Превышено время проверки; непроверенные файлы не помечены дубликатами"
				d.mu.Unlock()
				break
			}
		} else {
			found[c.ID] = fingerprint
		}
		d.status.Scanned++
		d.mu.Unlock()
	}
	// Retain only real duplicate groups; an individual hash is not useful for
	// matching future, possibly modified files until explicitly rescanned.
	groups := make(map[string][]string)
	for id, f := range found {
		key := f.Streamer + "\x00" + strconv.FormatInt(f.Size, 10) + ":" + f.SHA256
		groups[key] = append(groups[key], id)
	}
	matches := make(map[string]historyFileFingerprint)
	exactGroups := 0
	for _, ids := range groups {
		if len(ids) >= 2 {
			exactGroups++
			for _, id := range ids {
				matches[id] = found[id]
			}
		}
	}
	d.mu.Lock()
	d.fingerprints = matches
	d.status.ExactGroups = exactGroups
	d.status.Running = false
	d.status.Completed = true
	d.status.CheckedAt = time.Now().UTC()
	d.mu.Unlock()
}

func (d *historyDuplicateScanner) snapshot() historyDuplicateStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status
}

func (d *historyDuplicateScanner) validFingerprints(records []Record) map[string]string {
	d.mu.Lock()
	stored := make(map[string]historyFileFingerprint, len(d.fingerprints))
	for id, f := range d.fingerprints {
		stored[id] = f
	}
	d.mu.Unlock()
	valid := map[string]string{}
	for _, rec := range records {
		f, ok := stored[rec.ID]
		if !ok || rec.Status != "done" || rec.RecoveryPartial || len(rec.Files) != 1 || filepath.Clean(rec.Files[0].Path) != f.Path {
			continue
		}
		st, err := os.Lstat(f.Path)
		if err == nil && st.Mode().IsRegular() && st.Size() == f.Size && st.ModTime().Equal(f.Modified) && os.SameFile(st, f.FileInfo) {
			valid[rec.ID] = f.SHA256
		}
	}
	// A copy becomes uncertain if its counterpart was deleted/replaced.
	counts := map[string]int{}
	for id, digest := range valid {
		counts[stored[id].Streamer+"\x00"+digest]++
	}
	for id, digest := range valid {
		if counts[stored[id].Streamer+"\x00"+digest] < 2 {
			delete(valid, id)
		}
	}
	return valid
}

func (a *API) handleHistoryDuplicates(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodGet:
		httpapi.WriteJSON(w, 200, a.historyDups.snapshot())
	case http.MethodPost:
		status, err := a.historyDups.begin(a.store.read())
		if err != nil {
			code := http.StatusConflict
			if !status.Running {
				code = http.StatusUnprocessableEntity
			}
			httpapi.WriteError(w, code, err.Error())
		} else {
			httpapi.WriteJSON(w, http.StatusAccepted, status)
		}
	default:
		httpapi.WriteError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
	}
	return true
}
