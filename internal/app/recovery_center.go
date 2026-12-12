package app

// The Recovery Workbench combines existing durable jobs, source checkpoints
// and the HLS timeline into a read-only preflight. The browser never submits
// filesystem paths. Repairs are explicit, source-preserving queue jobs.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

type RecoverySource struct {
	Index     int    `json:"index"`
	Format    string `json:"format"`
	State     string `json:"state"` // present, missing, unsafe, pending, checkpoint_ok, checkpoint_bad
	Bytes     int64  `json:"bytes,omitempty"`
	Committed int64  `json:"committed_bytes,omitempty"`
}

type RecoveryCandidate struct {
	Dismissed    bool             `json:"dismissed"`
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Title        string           `json:"title"`
	StartedAt    time.Time        `json:"started_at"`
	Status       string           `json:"status"`
	Verification string           `json:"verification"`
	State        string           `json:"state"` // ready, blocked, pending_seal, busy, healthy
	Explanation  string           `json:"explanation"`
	CanRepair    bool             `json:"can_repair"`
	CanPrepare   bool             `json:"can_prepare"`
	SourceCount  int              `json:"source_count"`
	Missing      uint64           `json:"missing_segments"`
	Parts        []RecoverySource `json:"parts"`
}

type RecordingPassport struct {
	RecordID            string               `json:"record_id"`
	State               string               `json:"state"`
	Verification        string               `json:"verification"`
	RecordedSeconds     float64              `json:"recorded_seconds"`
	MissingSegments     uint64               `json:"missing_segments"`
	Reconnects          int                  `json:"reconnects"`
	SegmentRetries      uint64               `json:"segment_retries"`
	RecoveredSegments   uint64               `json:"recovered_segments"`
	HLSIndexAvailable   bool                 `json:"hls_index_available"`
	HLSIndexedSegments  int                  `json:"hls_indexed_segments"`
	ProgramDateCoverage float64              `json:"program_date_coverage"`
	KnownLostSeconds    float64              `json:"known_lost_seconds"`
	LostDurationKnown   bool                 `json:"lost_duration_known"`
	GapCount            int                  `json:"gap_count"`
	Gaps                []captureTimelineGap `json:"gaps"`
	QualityMapAvailable bool                 `json:"quality_map_available"`
	DamagedIntervals    int                  `json:"damaged_intervals"`
	Processing          []map[string]any     `json:"processing"`
	Caveat              string               `json:"caveat"`
}

// capturePartSafe permits a .part extension for *read-only* inspection.
// The deletion validator intentionally forbids .part, so do not weaken it.
func capturePartSafe(path, root string) error {
	if !filepath.IsAbs(path) || !filepath.IsAbs(root) || !strings.HasSuffix(path, ".part") {
		return errors.New("invalid path")
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errors.New("outside recording root")
	}
	if ext := captureSourceExtension(path); ext != ".ts" && ext != ".mp4" && ext != ".aac" {
		return errors.New("unsupported source")
	}
	walk := root
	for _, name := range strings.Split(rel, string(os.PathSeparator)) {
		walk = filepath.Join(walk, name)
		st, err := os.Lstat(walk)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe symlink component")
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	realRel, err := filepath.Rel(realRoot, realPath)
	if err != nil || realRel == ".." || filepath.IsAbs(realRel) || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
		return errors.New("unsafe source path")
	}
	return nil
}

func recoverySource(part Part, idx int, root string) RecoverySource {
	format := captureSourceExtension(part.Path)
	if strings.EqualFold(filepath.Ext(part.Path), ".mov") {
		format = ".mov"
	}
	r := RecoverySource{Index: idx, Format: format, State: "missing"}
	if r.Format == "" || !filepath.IsAbs(part.Path) || strings.TrimSpace(root) == "" {
		r.State = "unsafe"
		return r
	}
	// This check rejects traversal, symlinks and paths outside the configured
	// recording root, just like the existing repair queue preflight.
	var err error
	if strings.HasSuffix(part.Path, ".part") {
		err = capturePartSafe(part.Path, root)
	} else {
		_, err = validateDeletePath(part.Path, root)
	}
	if err != nil {
		if os.IsNotExist(err) {
			r.State = "missing"
		} else {
			r.State = "unsafe"
		}
		return r
	}
	st, err := os.Lstat(part.Path)
	if err != nil {
		return r
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		r.State = "unsafe"
		return r
	}
	r.Bytes = st.Size()
	r.State = "present"
	if !strings.HasSuffix(part.Path, ".part") {
		return r
	}
	r.State = "checkpoint_bad"
	cp, err := loadSegmentCheckpoint(part.Path)
	if err != nil || cp.Version != 2 || cp.Bytes > st.Size() || cp.LastSegmentBytes <= 0 {
		return r
	}
	f, err := os.Open(part.Path)
	if err != nil {
		return r
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		_ = f.Close()
		return r
	}
	err = validateCheckpointTail(f, cp)
	_ = f.Close()
	if err != nil {
		return r
	}
	r.State, r.Committed = "checkpoint_ok", cp.Bytes
	return r
}

func recoveryCandidate(rec Record, settings Settings, busy bool) RecoveryCandidate {
	c := RecoveryCandidate{Dismissed: issueDismissed(rec), ID: rec.ID, Name: rec.Name, Title: rec.Title, StartedAt: rec.StartedAt,
		Status: rec.Status, Verification: rec.Verification.Status, SourceCount: len(rec.SourceFiles), Missing: rec.MissingSegments,
		State: "blocked", Parts: []RecoverySource{}}
	if rec.Status == "recording" || rec.Status == "finalizing" || rec.Status == "interrupted" {
		c.State, c.Explanation = "busy", "Запись или обработка ещё не завершена"
		return c
	}
	if busy {
		c.State, c.Explanation = "busy", "Для записи уже запущена обработка"
		return c
	}
	if len(rec.Files) == 0 {
		c.Explanation = "Нет зарегистрированных частей для восстановления"
		return c
	}
	if len(rec.Files) > 256 {
		c.Explanation = "Слишком много исходных частей: требуется ручная проверка"
		return c
	}
	root := rootForRecord(rec, settings)
	ready, pending, damaged, unsupported := true, false, false, false
	for i, part := range rec.Files {
		s := recoverySource(part, i+1, root)
		c.Parts = append(c.Parts, s)
		switch s.State {
		case "present":
			if s.Format != ".ts" && s.Format != ".mp4" && s.Format != ".mov" {
				unsupported, ready = true, false
			}
		case "checkpoint_ok":
			pending, ready = true, false
			if s.Format != ".ts" {
				unsupported = true
			}
		case "checkpoint_bad":
			damaged, ready = true, false
		default:
			ready = false
		}
	}
	switch {
	case damaged:
		c.Explanation = "Незавершённый источник без достоверной контрольной точки. Нужна ручная диагностика; исходник не изменён"
	case pending && !damaged && !unsupported && len(c.Parts) > 0 && allSourcesUsable(c.Parts) && !rec.SourceHasSeparateAudio:
		c.State, c.Explanation, c.CanPrepare = "pending_seal", "Можно подготовить подтверждённую часть TS в отдельном файле. Исходный .part и журнал сохранятся", true
	case pending && !damaged:
		c.Explanation = "Автоматическая подготовка доступна только для совместимых TS-частей без раздельной дорожки; оригиналы сохранены"
	case !ready:
		c.Explanation = "Один или несколько файлов отсутствуют, небезопасны либо имеют неподдерживаемый формат"
	case rec.Status == "done" && rec.Verification.Status == "verified" && !rec.RecoveryPartial && rec.MissingSegments == 0:
		c.State, c.Explanation = "healthy", "Готовое проверенное видео; повторное восстановление не требуется"
	default:
		c.State, c.Explanation, c.CanRepair = "ready", "Исходники доступны. Можно запустить безопасную сборку без удаления оригиналов", true
	}
	return c
}

// Every source must be present or backed by a verified checkpoint.
func allSourcesUsable(parts []RecoverySource) bool {
	for _, part := range parts {
		if part.State != "present" && part.State != "checkpoint_ok" {
			return false
		}
	}
	return len(parts) > 0
}

// A passport never infers a fake percentage from raw segment counts. Missing
// time is known only when Program-Date-Time exists on both sides of a loss.
// Advertisement and discontinuity spans are not treated as lost content.
func (a *API) recordingPassport(rec Record) RecordingPassport {
	p := RecordingPassport{RecordID: rec.ID, State: rec.Status, Verification: rec.Verification.Status,
		RecordedSeconds: rec.DurationSeconds, MissingSegments: rec.MissingSegments, Reconnects: rec.Reconnects,
		SegmentRetries: rec.SegmentRetries, RecoveredSegments: rec.RecoveredSegments,
		Gaps: []captureTimelineGap{}, Processing: []map[string]any{},
		LostDurationKnown: rec.MissingSegments == 0,
		Caveat:            "Отсутствие ошибок HLS не доказывает декодируемость каждого кадра. Процент полного покрытия не рассчитывается без надёжной длительности исходного эфира."}
	timeline, err := readCaptureTimeline(rec)
	if err == nil && timeline.Available {
		p.HLSIndexAvailable = true
		p.HLSIndexedSegments = timeline.Segments
		p.ProgramDateCoverage = timeline.Coverage
		p.GapCount = timeline.GapCount
		p.Gaps = timeline.Gaps
		var documented uint64
		clockEvidence := true
		for _, gap := range timeline.Gaps {
			if gap.Reason != "missing_segments" {
				continue
			}
			documented += gap.MissingSegments
			if gap.Seconds > 0 {
				p.KnownLostSeconds += gap.Seconds
			} else {
				clockEvidence = false
			}
		}
		if rec.MissingSegments > 0 {
			p.LostDurationKnown = clockEvidence && documented == rec.MissingSegments && len(timeline.Gaps) == timeline.GapCount
		}
	} else if rec.MissingSegments != 0 {
		p.LostDurationKnown = false
	}
	if saved, err := a.getQualityMap(rec); err == nil {
		p.QualityMapAvailable = true
		p.DamagedIntervals = saved.Damaged
	}
	if a.manager != nil && a.manager.queue != nil {
		for _, job := range a.manager.queue.List() {
			if job.RecordID != rec.ID {
				continue
			}
			p.Processing = append(p.Processing, map[string]any{
				"id": job.ID, "kind": job.Kind, "state": job.State,
				"attempts": job.Attempts, "updated_at": job.UpdatedAt,
				"last_error": redactDiagnostics(job.LastError),
			})
			if len(p.Processing) >= 20 {
				break
			}
		}
	}
	return p
}

func (a *API) handleRecoveryWorkbench(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/recovery/dismiss" && r.Method == http.MethodPost {
		body, err := httpapi.DecodePatch(r)
		var id string
		var dismiss bool
		if err != nil || len(body) != 2 || json.Unmarshal(body["record_id"], &id) != nil || !validSearchID(id) || json.Unmarshal(body["dismiss"], &dismiss) != nil {
			httpapi.WriteError(w, 400, "Укажите запись и действие")
			return true
		}
		a.store.actionsMu.Lock()
		defer a.store.actionsMu.Unlock()
		rec, ok := findRecordByID(a.store.read().Recordings, id)
		if !ok {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		if err := a.mayRemoveRecord(rec); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		rec.DismissedIssue = ""
		if dismiss {
			rec.DismissedIssue = issueSignature(rec)
		}
		if err := a.store.updateRecord(rec); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]bool{"ok": true})
		return true
	}
	if r.URL.Path != "/api/recovery/records" && r.URL.Path != "/api/recovery/passport" && r.URL.Path != "/api/recovery/queue" && r.URL.Path != "/api/recovery/prepare" {
		return false
	}
	if a.manager == nil {
		httpapi.WriteError(w, http.StatusServiceUnavailable, "Менеджер недоступен")
		return true
	}
	switch r.URL.Path {
	case "/api/recovery/passport":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		id := r.URL.Query().Get("record_id")
		if !validSearchID(id) || strings.ContainsAny(id, "/\\") {
			httpapi.WriteError(w, 400, "Неверный ID записи")
			return true
		}
		record, ok := findRecordByID(a.store.read().Recordings, id)
		if !ok {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		httpapi.WriteJSON(w, 200, a.recordingPassport(record))
	case "/api/recovery/records":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		q := r.URL.Query()
		limit, err := boundedQueryInt(q.Get("limit"), 40, 1, 100)
		if err != nil {
			httpapi.WriteError(w, 400, "Некорректный limit")
			return true
		}
		offset, err := boundedQueryInt(q.Get("offset"), 0, 0, 1000000)
		if err != nil {
			httpapi.WriteError(w, 400, "Некорректный offset")
			return true
		}
		only := q.Get("scope")
		if only != "" && only != "problems" && only != "all" {
			httpapi.WriteError(w, 400, "Некорректный scope")
			return true
		}
		busy := map[string]bool{}
		if a.manager.queue != nil {
			for _, job := range a.manager.queue.List() {
				if job.State == jobs.Pending || job.State == jobs.Running || job.State == jobs.Cancelling || job.State == jobs.Paused {
					if jobs.IsMedia(job.Kind) {
						busy[job.RecordID] = true
					}
				}
			}
		}
		state := a.store.read()
		sort.SliceStable(state.Recordings, func(i, j int) bool { return state.Recordings[i].StartedAt.After(state.Recordings[j].StartedAt) })
		rows := []RecoveryCandidate{}
		total := 0
		for _, rec := range state.Recordings {
			// Build only the requested page: checking every full checkpoint
			// across a very large library would be expensive.
			if only == "problems" && issueDismissed(rec) {
				continue
			}
			if only == "problems" && rec.Status == "done" && rec.Verification.Status == "verified" && !rec.RecoveryPartial && rec.MissingSegments == 0 && len(rec.RemuxErrors) == 0 && recordingFileIssue(rec, state.Settings) == "" {
				continue
			}
			if total >= offset && len(rows) < limit {
				rows = append(rows, recoveryCandidate(rec, state.Settings, busy[rec.ID]))
			}
			total++
		}
		httpapi.WriteJSON(w, 200, map[string]any{"items": rows, "total": total, "limit": limit, "offset": offset})
	case "/api/recovery/prepare":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 2 {
			httpapi.WriteError(w, 400, "Требуются record_id и confirm")
			return true
		}
		var request struct {
			RecordID string `json:"record_id"`
			Confirm  bool   `json:"confirm"`
		}
		raw, _ := json.Marshal(body)
		if json.Unmarshal(raw, &request) != nil || !request.Confirm || !validSearchID(request.RecordID) || strings.ContainsAny(request.RecordID, "/\\") {
			httpapi.WriteError(w, 400, "Подтвердите подготовку исходников")
			return true
		}
		// Serialize operator decisions with each other and deletion. Without
		// this lock two HTTP requests can both pass the queue preflight and
		// create two different repair jobs for the same recording.
		a.store.actionsMu.Lock()
		defer a.store.actionsMu.Unlock()
		state := a.store.read()
		rec, ok := findRecordByID(state.Recordings, request.RecordID)
		if !ok {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		busy := false
		if a.manager.queue != nil {
			for _, job := range a.manager.queue.List() {
				if job.RecordID == rec.ID && jobs.IsMedia(job.Kind) && (job.State == jobs.Pending || job.State == jobs.Running || job.State == jobs.Cancelling || job.State == jobs.Paused) {
					busy = true
					break
				}
			}
		}
		c := recoveryCandidate(rec, state.Settings, busy)
		if !c.CanPrepare {
			httpapi.WriteError(w, 409, c.Explanation)
			return true
		}
		jobID, e := uniqueMediaJobID("salvage")
		if e != nil {
			httpapi.WriteError(w, 500, "Не удалось создать идентификатор задачи")
			return true
		}
		if _, e = a.manager.queue.Enqueue(jobs.Job{ID: jobID, Kind: jobs.PrepareSources, RecordID: rec.ID}); e != nil {
			httpapi.WriteError(w, 409, e.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, map[string]any{"queued": true, "record_id": rec.ID, "job_id": jobID, "mode": "source_preserving_prepare"})
	case "/api/recovery/queue":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 3 {
			httpapi.WriteError(w, 400, "Требуются record_id, encoder, confirm")
			return true
		}
		var request struct {
			RecordID string `json:"record_id"`
			Encoder  string `json:"encoder"`
			Confirm  bool   `json:"confirm"`
		}
		raw, _ := json.Marshal(body)
		if json.Unmarshal(raw, &request) != nil || !request.Confirm || !validSearchID(request.RecordID) || request.Encoder != "copy" {
			httpapi.WriteError(w, 400, "Подтвердите безопасную сборку без перекодирования")
			return true
		}
		// Preflight and enqueue must be one decision per record even when
		// a browser retries a slow POST, and must not race with deletion.
		a.store.actionsMu.Lock()
		defer a.store.actionsMu.Unlock()
		state := a.store.read()
		rec, ok := findRecordByID(state.Recordings, request.RecordID)
		if !ok {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return true
		}
		busy := false
		if a.manager.queue != nil {
			for _, job := range a.manager.queue.List() {
				if job.RecordID == rec.ID && jobs.IsMedia(job.Kind) && (job.State == jobs.Pending || job.State == jobs.Running || job.State == jobs.Cancelling || job.State == jobs.Paused) {
					busy = true
					break
				}
			}
		}
		candidate := recoveryCandidate(rec, state.Settings, busy)
		if !candidate.CanRepair {
			httpapi.WriteError(w, 409, candidate.Explanation)
			return true
		}
		if err := a.queueRecovery(rec.ID, "copy"); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				httpapi.WriteError(w, 404, "Запись не найдена")
			} else {
				httpapi.WriteError(w, 409, err.Error())
			}
			return true
		}
		httpapi.WriteJSON(w, http.StatusAccepted, map[string]any{"queued": true, "record_id": rec.ID, "mode": "copy"})
	}
	return true
}

// Dismissing a warning never rewrites verification results. A new check or
// a change on disk makes a previously acknowledged issue visible again.
func issueSignature(rec Record) string {
	hash := sha256.New()
	fmt.Fprintln(hash, rec.Status, rec.MissingSegments, rec.RecoveryPartial, rec.Verification.Status, rec.Verification.CheckedAt.UnixNano())
	for _, parts := range [][]Part{rec.Files, rec.SourceFiles} {
		for _, p := range parts {
			fmt.Fprintln(hash, p.Path, p.Bytes)
			fi, err := os.Lstat(p.Path)
			if err != nil {
				fmt.Fprintln(hash, err)
				continue
			}
			fmt.Fprintln(hash, fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
func issueDismissed(rec Record) bool {
	return rec.DismissedIssue != "" && rec.DismissedIssue == issueSignature(rec)
}
