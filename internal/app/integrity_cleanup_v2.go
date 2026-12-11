package app

// Destructive source cleanup is a two-stage, expiring, server-generated plan.
// All affected files must be exact registered sources of a fully decoded MP4,
// with no capture losses, errors or concurrent jobs. Nothing is automatic.
import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

type sourceCleanupItem struct {
	RecordID string `json:"record_id"`
	Streamer string `json:"streamer"`
	Bytes    int64  `json:"bytes"`
	Files    int    `json:"files"`
}
type sourceCandidate struct {
	rec     Record
	sources []string
	stats   []os.FileInfo
	total   int64
}
type sourceCleanupPlan struct {
	token   string
	created time.Time
	expires time.Time
	items   []sourceCandidate
}

// Explain why a preview offers zero files instead of silently implying that
// the cleanup API is not implemented. These are counts, never delete targets.
type sourceCleanupBreakdown struct {
	Records          int `json:"records"`
	WithoutSources   int `json:"without_sources"`
	Incomplete       int `json:"incomplete"`
	NotFullyVerified int `json:"not_fully_verified"`
	Retention        int `json:"retention"`
	Unsafe           int `json:"unsafe"`
	LimitReached     int `json:"limit_reached"`
	Eligible         int `json:"eligible"`
}
type sourceCleanupState struct {
	sync.Mutex
	plan sourceCleanupPlan
}
type storageRetention struct {
	ByStreamer  map[string]int `json:"by_streamer"`
	DefaultDays int            `json:"default_days"`
}

var sourcePartPattern = regexp.MustCompile(`^part-[0-9]{4}(?:-mux)?\.(?:ts|mp4|mov)$`)
var visibleSourcePattern = regexp.MustCompile(`^source [0-9]{2,4}\.(?:ts|mp4|mov|aac)$`)

func (a *API) policyPath() string {
	return filepath.Join(filepath.Dir(a.store.file), "source-retention.json")
}
func (a *API) readRetention() storageRetention {
	out := storageRetention{DefaultDays: 30, ByStreamer: map[string]int{}}
	raw, err := os.ReadFile(a.policyPath())
	if err != nil {
		return out
	}
	var stored storageRetention
	if json.Unmarshal(raw, &stored) != nil || stored.DefaultDays < 0 || stored.DefaultDays > 3650 {
		return out
	}
	for k, v := range stored.ByStreamer {
		if len(k) < 130 && v >= 0 && v <= 3650 {
			out.ByStreamer[k] = v
		}
	}
	out.DefaultDays = stored.DefaultDays
	return out
}
func recordRetentionKey(rec Record, state DiskState) string {
	byID := map[string]Channel{}
	for _, ch := range state.Channels {
		byID[ch.ID] = ch
	}
	key, _, _ := historyStreamerKey(rec, byID)
	return key
}
func (a *API) safeSourceCandidate(rec Record, state DiskState, all []Record) (sourceCandidate, error) {
	out := sourceCandidate{rec: rec}
	if rec.Status != "done" || len(rec.Files) != 1 || len(rec.SourceFiles) < 1 || rec.RecoveryPartial || rec.MissingSegments > 0 || len(rec.RemuxErrors) > 0 || rec.CaptureEndState == "incomplete" {
		return out, errors.New("Неполная запись или исходников нет")
	}
	if rec.Verification.Status != "verified" || rec.Verification.CheckedAt.IsZero() || !strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") {
		return out, errors.New("Нет полного FFmpeg-декодирования")
	}
	if rec.Verification.DurationSeconds <= 0 || rec.DurationSeconds <= 0 || math.Abs(rec.DurationSeconds-rec.Verification.DurationSeconds) > math.Max(12, rec.DurationSeconds*0.015) {
		return out, errors.New("Длительности расходятся")
	}
	root, err := filepath.Abs(rootForRecord(rec, state.Settings))
	if err != nil {
		return out, err
	}
	output := rec.Files[0].Path
	if strings.ToLower(filepath.Ext(output)) != ".mp4" {
		return out, errors.New("Итоговый файл не MP4")
	}
	if _, err = validateDeletePath(output, root); err != nil {
		return out, err
	}
	st, err := os.Lstat(output)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() != rec.Files[0].Bytes || st.ModTime().After(rec.Verification.CheckedAt.Add(2*time.Second)) {
		return out, errors.New("MP4 изменён после проверки")
	}
	// Never touch streams still used by ANY job or another record.
	if a.manager.queue != nil {
		for _, j := range a.manager.queue.List() {
			if j.RecordID == rec.ID && (j.State == jobs.Pending || j.State == jobs.Running || j.State == jobs.Cancelling) {
				return out, errors.New("Есть активная задача")
			}
		}
	}
	expectedWork := workDirFor(rec.OutputStem)
	expectedVisible := rec.OutputStem + " - sources"
	used := map[string]bool{}
	for _, part := range rec.SourceFiles {
		source := part.Path
		if source == "" || filepath.Clean(source) == filepath.Clean(output) || used[filepath.Clean(source)] {
			return out, errors.New("Неправильный или повторяющийся исходник")
		}
		used[filepath.Clean(source)] = true
		if rec.ImportVODID != "" {
			// Existing imported-VOD protection verifies original file naming.
			var matched bool
			if a.manager.queue != nil {
				for _, j := range a.manager.queue.List() {
					if j.Kind == jobs.ImportVOD && j.RecordID == rec.ID && j.State == jobs.Done {
						verified, _, e := vodSourceForJob(rec, j, state.Settings)
						if e == nil && filepath.Clean(verified) == filepath.Clean(source) {
							matched = true
						}
						break
					}
				}
			}
			if !matched || len(rec.SourceFiles) != 1 {
				return out, errors.New("Исходник VOD не подтверждён задачей импорта")
			}
		} else {
			// Recorded HLS files are born beneath this particular session workdir.
			inWork := filepath.Clean(filepath.Dir(source)) == filepath.Clean(expectedWork) && sourcePartPattern.MatchString(filepath.Base(source))
			inVisible := filepath.Clean(filepath.Dir(source)) == filepath.Clean(expectedVisible) && visibleSourcePattern.MatchString(filepath.Base(source))
			if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) || (!inWork && !inVisible) {
				return out, errors.New("Исходник не принадлежит рабочей или опубликованной папке записи")
			}
		}
		checked, err := validateDeletePath(source, root)
		if err != nil {
			return out, err
		}
		original, err := os.Lstat(checked)
		if err != nil || !original.Mode().IsRegular() || original.Size() <= 0 {
			return out, errors.New("Небезопасный или исчезнувший исходник")
		}
		if part.Bytes > 0 && part.Bytes != original.Size() {
			return out, errors.New("Размер исходника изменился")
		}
		if os.SameFile(original, st) {
			return out, errors.New("Исходник совпадает с MP4")
		}
		for _, other := range all {
			if other.ID == rec.ID {
				continue
			}
			for _, p := range append(append([]Part{}, other.Files...), other.SourceFiles...) {
				if filepath.Clean(p.Path) == filepath.Clean(source) {
					return out, errors.New("Исходник используется другим архивом")
				}
				// Hard-links count too when they point at an existing file.
				if p.Path != "" {
					if o, e := os.Lstat(p.Path); e == nil && os.SameFile(original, o) {
						return out, errors.New("Исходник используется другим архивом")
					}
				}
			}
		}
		out.sources = append(out.sources, checked)
		out.stats = append(out.stats, original)
		out.total += original.Size()
	}
	// Imported media must meet its original checkpoint duration, too.
	if rec.ImportVODID != "" {
		if err := vodCanDiscardSource(rec); err != nil {
			return out, err
		}
	}
	return out, nil
}
func (a *API) getSourceCandidates(limit int, ignoreRetention bool) ([]sourceCandidate, int64, sourceCleanupBreakdown) {
	state := a.store.read()
	policy := a.readRetention()
	records := append([]Record(nil), state.Recordings...)
	sort.Slice(records, func(i, j int) bool { return records[i].StartedAt.Before(records[j].StartedAt) })
	result := []sourceCandidate{}
	var total int64
	counts := sourceCleanupBreakdown{Records: len(records)}
	for _, rec := range records {
		// Show the first blocking reason for each recording; even an unsafe
		// candidate never receives a deletion token.
		if len(rec.SourceFiles) == 0 {
			counts.WithoutSources++
			continue
		}
		if rec.Status != "done" || rec.CaptureEndState == "incomplete" || rec.RecoveryPartial || rec.MissingSegments > 0 || len(rec.RemuxErrors) > 0 {
			counts.Incomplete++
			continue
		}
		if rec.Verification.Status != "verified" || !strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") || rec.Verification.CheckedAt.IsZero() {
			counts.NotFullyVerified++
			continue
		}
		key := recordRetentionKey(rec, state)
		days, ok := policy.ByStreamer[key]
		if !ok {
			days = policy.DefaultDays
		}
		if !ignoreRetention && (days == 0 || rec.StartedAt.IsZero() || time.Since(rec.StartedAt) < time.Duration(days)*24*time.Hour) {
			counts.Retention++
			continue
		}
		if len(result) >= limit {
			counts.LimitReached++ // not included in this bounded plan
			continue
		}
		candidate, err := a.safeSourceCandidate(rec, state, records)
		if err != nil {
			counts.Unsafe++
			continue
		}
		result = append(result, candidate)
		counts.Eligible++
		total += candidate.total
	}
	return result, total, counts
}
func (a *API) handleSafeSources(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/storage/policies" && path != "/api/integrity/sources/preview" && path != "/api/integrity/sources/cleanup" {
		return false
	}
	if path == "/api/storage/policies" {
		if r.Method == http.MethodGet {
			httpapi.WriteJSON(w, 200, a.readRetention())
			return true
		}
		if r.Method != http.MethodPut {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 2 {
			httpapi.WriteError(w, 400, "Нужны default_days и by_streamer")
			return true
		}
		var policy storageRetention
		raw, _ := json.Marshal(body)
		if json.Unmarshal(raw, &policy) != nil || policy.DefaultDays < 0 || policy.DefaultDays > 3650 || len(policy.ByStreamer) > 300 {
			httpapi.WriteError(w, 400, "Неверные параметры хранения")
			return true
		}
		for key, days := range policy.ByStreamer {
			if len(key) > 130 || !strings.Contains(key, ":") || days < 0 || days > 3650 {
				httpapi.WriteError(w, 400, "Некорректная политика канала")
				return true
			}
		}
		a.store.actionsMu.Lock()
		defer a.store.actionsMu.Unlock()
		buf, _ := json.MarshalIndent(policy, "", "  ")
		if err := atomicfile.Write(a.policyPath(), buf, 0600); err != nil {
			httpapi.WriteError(w, 500, "Не удалось сохранить политику")
			return true
		}
		httpapi.WriteJSON(w, 200, policy)
		return true
	}
	if r.Method != http.MethodPost {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	body, err := httpapi.DecodePatch(r)
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return true
	}
	if path == "/api/integrity/sources/preview" {
		ignoreRetention := false
		if len(body) > 1 {
			httpapi.WriteError(w, 400, "Разрешён только параметр ignore_retention")
			return true
		}
		if raw, ok := body["ignore_retention"]; ok {
			if json.Unmarshal(raw, &ignoreRetention) != nil {
				httpapi.WriteError(w, 400, "ignore_retention должен быть true или false")
				return true
			}
		} else if len(body) > 0 {
			httpapi.WriteError(w, 400, "Не передавайте пути файлов")
			return true
		}
		items, total, breakdown := a.getSourceCandidates(100, ignoreRetention)
		nonce := make([]byte, 24)
		if _, err = rand.Read(nonce); err != nil {
			httpapi.WriteError(w, 500, "Токен недоступен")
			return true
		}
		token := hex.EncodeToString(nonce)
		a.cleanupState.Lock()
		a.cleanupState.plan = sourceCleanupPlan{token: token, created: time.Now(), expires: time.Now().Add(5 * time.Minute), items: items}
		a.cleanupState.Unlock()
		summaries := []sourceCleanupItem{}
		for _, candidate := range items {
			summaries = append(summaries, sourceCleanupItem{RecordID: candidate.rec.ID, Streamer: candidate.rec.Name, Files: len(candidate.sources), Bytes: candidate.total})
		}
		httpapi.WriteJSON(w, 200, map[string]any{"token": token, "expires_at": time.Now().Add(5 * time.Minute), "items": summaries, "bytes": total, "ignore_retention": ignoreRetention, "breakdown": breakdown, "note": "Удаляются только зарегистрированные исходные части после полной проверки. План не включает сомнительные файлы."})
		return true
	}
	if len(body) != 2 {
		httpapi.WriteError(w, 400, "Нужны token и confirm")
		return true
	}
	var token string
	var confirm bool
	if json.Unmarshal(body["token"], &token) != nil || json.Unmarshal(body["confirm"], &confirm) != nil || !confirm || len(token) != 48 {
		httpapi.WriteError(w, 400, "Подтвердите текущий план")
		return true
	}
	a.cleanupState.Lock()
	plan := a.cleanupState.plan
	a.cleanupState.plan = sourceCleanupPlan{}
	a.cleanupState.Unlock()
	if plan.token != token || time.Now().After(plan.expires) || len(plan.items) == 0 {
		httpapi.WriteError(w, 409, "План устарел. Пересканируйте исходники")
		return true
	}
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	var freed int64
	removed := 0
	failed := []string{}
	for _, candidate := range plan.items {
		latest := a.store.read()
		rec, found := findRecordByID(latest.Recordings, candidate.rec.ID)
		if !found {
			failed = append(failed, candidate.rec.ID+": запись исчезла")
			continue
		}
		current, e := a.safeSourceCandidate(rec, latest, latest.Recordings)
		if e != nil || len(current.sources) != len(candidate.sources) || !rec.Verification.CheckedAt.Equal(candidate.rec.Verification.CheckedAt) {
			failed = append(failed, rec.ID+": проверка изменилась")
			continue
		}
		equal := true
		for i, source := range candidate.sources {
			if current.sources[i] != source || !os.SameFile(current.stats[i], candidate.stats[i]) || current.stats[i].Size() != candidate.stats[i].Size() || !current.stats[i].ModTime().Equal(candidate.stats[i].ModTime()) {
				equal = false
				break
			}
		}
		if !equal {
			failed = append(failed, rec.ID+": исходник изменён")
			continue
		}
		// First commit the retained MP4 and remove source references from history.
		updated := rec
		updated.SourceFiles = nil
		if err := a.store.updateRecord(updated); err != nil {
			failed = append(failed, rec.ID+": ошибка каталога")
			continue
		}
		for i, path := range candidate.sources {
			if err := os.Remove(path); err != nil {
				// We may already have removed earlier members; register remaining paths.
				latestRec := updated
				for j := i; j < len(rec.SourceFiles); j++ {
					latestRec.SourceFiles = append(latestRec.SourceFiles, rec.SourceFiles[j])
				}
				_ = a.store.updateRecord(latestRec)
				failed = append(failed, fmt.Sprintf("%s: не удалось удалить исходник %d", rec.ID, i+1))
				break
			}
			removed++
			freed += candidate.stats[i].Size()
		}
	}
	httpapi.WriteJSON(w, 200, map[string]any{"removed_files": removed, "freed_bytes": freed, "errors": failed})
	return true
}
