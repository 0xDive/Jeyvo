package app

// Live DVR is deliberately a bounded, read-only snapshot of a still-growing
// TS capture. FFmpeg remuxes the most recent up-to-20 minutes to immutable MP4
// files, so Chromium/Firefox can seek without third-party JS or reading a
// partially written MP4. Polling does not restart FFmpeg for every request.
// No part of the active capture is renamed, truncated, or deleted here.
import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

type dvrSnapshot struct {
	Revision  int       `json:"revision"`
	Path      string    `json:"-"`
	Start     float64   `json:"start_seconds"`
	Duration  float64   `json:"duration_seconds"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}
type dvrSession struct {
	Building        bool        `json:"building"`
	LastAttempt     time.Time   `json:"last_attempt,omitempty"`
	Error           string      `json:"error,omitempty"`
	Latest          dvrSnapshot `json:"latest"`
	Previous        dvrSnapshot `json:"-"`
	LastSourceBytes int64       `json:"-"`
}
type dvrCache struct {
	sync.Mutex
	sessions   map[string]*dvrSession
	processing chan struct{}
	lastPrune  time.Time
}

func (c *dvrCache) get(id string) *dvrSession {
	if c.sessions == nil {
		c.sessions = map[string]*dvrSession{}
	}
	if c.processing == nil {
		c.processing = make(chan struct{}, 1)
	}
	state := c.sessions[id]
	if state == nil {
		state = &dvrSession{}
		c.sessions[id] = state
	}
	return state
}

// Use the actual file length, not the last catalog checkpoint. The current
// .ts.part can grow between persisted progress updates.
func dvrPartSize(part Part) int64 {
	if !filepath.IsAbs(part.Path) || !(strings.HasSuffix(strings.ToLower(part.Path), ".ts.part") || strings.HasSuffix(strings.ToLower(part.Path), ".ts")) {
		return 0
	}
	st, err := os.Lstat(part.Path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 64*1024 {
		return 0
	}
	return st.Size()
}
func playableCapturePart(part Part) bool { return dvrPartSize(part) > 0 }

// Select complete parts and a bounded tail from the current part, preserving
// the capture clock offset for synchronized replay of the archived chat.
func dvrInputParts(rec Record) ([]Part, float64, int64) {
	total := rec.DurationSeconds
	kept := make([]Part, 0, 4)
	selected := float64(0)
	sourceBytes := int64(0)
	for i := len(rec.Files) - 1; i >= 0; i-- {
		p := rec.Files[i]
		size := dvrPartSize(p)
		if size <= 0 || p.Duration <= 0 {
			continue
		}
		p.Bytes = size
		kept = append(kept, p)
		selected += p.Duration
		sourceBytes += size
		if selected >= 1200 || len(kept) >= 16 {
			break
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	start := total - selected
	if start < 0 {
		start = 0
	}
	return kept, start, sourceBytes
}

// After unclean termination snapshots have no in-memory owner. Only generated
// temp MP4 names in the dedicated DVR cache are eligible; originals, symlinks
// and files still referenced by a live session must never be deleted.
var dvrTempName = regexp.MustCompile(`^jv-dvr-[A-Za-z0-9_-]{1,128}-[0-9]{1,10}\.mp4$`)

func dvrCacheSize(directory string) (int, int64) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0, 0
	}
	files, total := 0, int64(0)
	for _, entry := range entries {
		if !dvrTempName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		st, err := entry.Info()
		if err == nil && st.Mode().IsRegular() {
			files++
			total += st.Size()
		}
	}
	return files, total
}
func pruneOrphanDVRSnapshots(directory string, keep map[string]bool, olderThan time.Time) int {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !dvrTempName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		if keep[path] {
			continue
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || !st.ModTime().Before(olderThan) {
			continue
		}
		if os.Remove(path) == nil {
			removed++
		}
	}
	return removed
}

// Explicit safe cleanup, used by the Storage page. Never touches active
// snapshots, captures, completed MP4s or files outside the dedicated cache.
func (c *dvrCache) pruneNow(directory string, olderThan time.Time) int {
	c.Lock()
	keep := make(map[string]bool)
	for _, session := range c.sessions {
		if session.Latest.Path != "" {
			keep[session.Latest.Path] = true
		}
		if session.Previous.Path != "" {
			keep[session.Previous.Path] = true
		}
	}
	c.Unlock()
	return pruneOrphanDVRSnapshots(directory, keep, olderThan)
}
func (c *dvrCache) schedulePrune(directory string) {
	c.Lock()
	now := time.Now()
	if now.Sub(c.lastPrune) < time.Hour {
		c.Unlock()
		return
	}
	c.lastPrune = now
	keep := make(map[string]bool)
	for _, session := range c.sessions {
		if session.Latest.Path != "" {
			keep[session.Latest.Path] = true
		}
		if session.Previous.Path != "" {
			keep[session.Previous.Path] = true
		}
	}
	c.Unlock()
	go pruneOrphanDVRSnapshots(directory, keep, now.Add(-2*time.Hour))
}
func dvrConcatFile(parts []Part) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteString("ffconcat version 1.0\n")
	for _, p := range parts {
		if strings.ContainsAny(p.Path, "\r\n\x00") || !playableCapturePart(p) {
			return nil, errors.New("Недоступная часть записи")
		}
		path := strings.ReplaceAll(filepath.ToSlash(p.Path), "'", "'\\''")
		fmt.Fprintf(&buffer, "file '%s'\n", path)
	}
	return buffer.Bytes(), nil
}
func (a *API) buildDVRSnapshot(id string, sourceBytes int64, parts []Part, start float64) {
	c := &a.dvrCache
	defer func() { c.Lock(); c.get(id).Building = false; c.Unlock() }()
	select {
	case c.processing <- struct{}{}:
		defer func() { <-c.processing }()
	default:
		c.Lock()
		c.get(id).Error = "Создание DVR уже выполняется для другой записи"
		c.Unlock()
		return
	}
	// Avoid copying from a session that ended and was finalized while waiting.
	ctx, cancel := context.WithTimeout(a.manager.root, 4*time.Minute)
	defer cancel()
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		c.Lock()
		c.get(id).Error = "Для Live DVR нужен FFmpeg: " + shortError(err)
		c.Unlock()
		return
	}
	directory := filepath.Join(filepath.Dir(a.store.file), "dvr-cache")
	if err = os.MkdirAll(directory, 0700); err != nil {
		c.Lock()
		c.get(id).Error = shortError(err)
		c.Unlock()
		return
	}
	current := a.store.read().Recordings
	rec, found := findRecordByID(current, id)
	if !found || rec.Status != "recording" {
		return
	}
	// One invocation per requested revision. Old snapshots stay untouched until
	// the replacement is ready, avoiding broken in-progress HTTP range requests.
	target, err := os.CreateTemp(directory, "jv-dvr-"+id+"-*.mp4")
	if err != nil {
		c.Lock()
		c.get(id).Error = shortError(err)
		c.Unlock()
		return
	}
	name := target.Name()
	target.Close()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	manifest, err := dvrConcatFile(parts)
	if err != nil {
		c.Lock()
		c.get(id).Error = shortError(err)
		c.Unlock()
		return
	}
	input := ""
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-fflags", "+genpts"}
	if len(parts) == 1 {
		input = parts[0].Path
		args = append(args, "-i", input)
	} else {
		list, createErr := os.CreateTemp(directory, ".dvr-input-*.txt")
		if createErr != nil {
			return
		}
		defer os.Remove(list.Name())
		_ = list.Chmod(0600)
		if _, err = list.Write(manifest); err != nil {
			list.Close()
			return
		}
		if err = list.Close(); err != nil {
			return
		}
		input = list.Name()
		args = append(args, "-f", "concat", "-safe", "0", "-i", input)
	}
	// Only a rolling window: never remux a multi-hour file for every refresh.
	span := float64(0)
	for _, p := range parts {
		span += p.Duration
	}
	offset := span - 1200
	if offset > 0 {
		args = append(args, "-ss", strconv.FormatFloat(offset, 'f', 3, 64))
		start += offset
	}
	args = append(args, "-map", "0:v:0", "-map", "0:a?", "-c", "copy", "-sn", "-dn", "-avoid_negative_ts", "make_zero", "-movflags", "+faststart", "-f", "mp4", "-y", name)
	output, execErr := backgroundCommandContext(ctx, ffmpeg, args...).CombinedOutput()
	if execErr != nil {
		detail := strings.TrimSpace(string(output))
		if len(detail) > 320 {
			detail = detail[len(detail)-320:]
		}
		c.Lock()
		c.get(id).Error = shortError(fmt.Errorf("FFmpeg: %w (%s)", execErr, detail))
		c.Unlock()
		return
	}
	stat, err := os.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() < 2048 {
		c.Lock()
		c.get(id).Error = "DVR не создал видео"
		c.Unlock()
		return
	}
	verification, err := mediaverify.Verify(ctx, name, 0)
	if err != nil || verification.DurationSeconds < 1 || verification.Status != "verified" {
		c.Lock()
		c.get(id).Error = "Временный DVR MP4 не прошёл FFprobe"
		c.Unlock()
		return
	}
	// Timestamp drift in transport streams is best bounded by real MP4 duration.
	if rec.DurationSeconds > 0 && start+verification.DurationSeconds > rec.DurationSeconds+30 {
		start = rec.DurationSeconds - verification.DurationSeconds
	}
	if start < 0 {
		start = 0
	}
	c.Lock()
	s := c.get(id)
	old := s.Previous.Path
	s.Previous = s.Latest
	s.Latest = dvrSnapshot{Revision: s.Latest.Revision + 1, Path: name, Start: start, Duration: verification.DurationSeconds, Bytes: stat.Size(), CreatedAt: time.Now().UTC()}
	s.LastSourceBytes = sourceBytes
	s.Error = ""
	c.Unlock()
	name = "" // published snapshot, not a discarded temp file
	// Third-oldest file is evicted after the new snapshot becomes visible.
	if old != "" {
		_ = os.Remove(old)
	}
}
func (a *API) handleDVR(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/dvr/") {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	remainder := strings.TrimPrefix(r.URL.Path, "/api/dvr/")
	id, tail, _ := strings.Cut(remainder, "/")
	if !validSearchID(id) || (tail != "" && tail != "video" && !strings.HasPrefix(tail, "hls/")) {
		httpapi.WriteError(w, 404, "DVR не найден")
		return true
	}
	rec, ok := findRecordByID(a.store.read().Recordings, id)
	if !ok {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	if strings.HasPrefix(tail, "hls/") {
		a.serveDVRHLS(w, r, rec, tail)
		return true
	}
	// Byte-indexed recordings can be served directly from fully committed
	// segments. Do not run FFmpeg unless the viewer actually needs the legacy
	// MP4 fallback (old indexes, unsupported codecs or unsupported browsers).
	if tail == "" && r.URL.Query().Get("fallback") != "mp4" {
		if idx, err := dvrHLSRows(rec); err == nil {
			_, begin, end := dvrHLSManifest(id, idx)
			response := map[string]any{
				"live": idx.Live, "ready": true, "building": false, "mode": "hls_continuous",
				"playlist_url":   fmt.Sprintf("/api/dvr/%s/hls/index.m3u8", id),
				"latest":         dvrSnapshot{Revision: idx.First + len(idx.Rows) - 1, Start: begin, Duration: end - begin},
				"window_seconds": 1200, "refresh_seconds": 6,
				"note": "Непрерывный HLS из подтверждённых сегментов исходной записи без пересборки MP4 и изменения видеофайлов.",
			}
			httpapi.WriteJSON(w, 200, response)
			return true
		}
	}
	c := &a.dvrCache
	c.schedulePrune(filepath.Join(filepath.Dir(a.store.file), "dvr-cache"))
	c.Lock()
	state := c.get(id)
	if tail == "video" {
		rev, err := strconv.Atoi(r.URL.Query().Get("rev"))
		var path string
		if err == nil && rev > 0 {
			if state.Latest.Revision == rev {
				path = state.Latest.Path
			} else if state.Previous.Revision == rev {
				path = state.Previous.Path
			}
		}
		c.Unlock()
		if path == "" {
			httpapi.WriteError(w, 404, "Снимок DVR устарел, обновите плеер")
			return true
		}
		file, err := os.Open(path)
		if err != nil {
			httpapi.WriteError(w, 404, "Видео недоступно")
			return true
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			httpapi.WriteError(w, 404, "Видео недоступно")
			return true
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, filepath.Base(path), stat.ModTime(), file)
		return true
	}
	live := rec.Status == "recording"
	if live {
		parts, _, bytes := dvrInputParts(rec)
		ready := (len(parts) > 0 && bytes > 128*1024)
		if ready && !state.Building && (state.Latest.Path == "" || bytes > state.LastSourceBytes+512*1024) && time.Since(state.LastAttempt) > 35*time.Second {
			_, start, _ := dvrInputParts(rec)
			state.Building = true
			state.LastAttempt = time.Now()
			state.Error = ""
			go a.buildDVRSnapshot(id, bytes, parts, start)
		}
	}
	latest := state.Latest
	response := map[string]any{"live": live, "building": state.Building, "ready": latest.Path != "", "latest": latest, "error": state.Error, "mode": "mp4_snapshot", "window_seconds": 1200, "refresh_seconds": 35, "note": "DVR использует снимки последних 20 минут активных частей; это не низколатентный HLS. Новые кадры появляются после обновления снимка."}
	if latest.Path != "" {
		response["video_url"] = fmt.Sprintf("/api/dvr/%s/video?rev=%d", id, latest.Revision)
	}
	c.Unlock()
	httpapi.WriteJSON(w, 200, response)
	return true
}
