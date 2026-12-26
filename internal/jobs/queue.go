// Package jobs provides a durable, idempotent work queue using one atomic JSON
// document per task. No CGO or database daemon is required. The API is designed
// so the storage driver can be replaced with SQLite without changing workers.
package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

type Kind string

const (
	Finalize       Kind = "finalize"
	Notify         Kind = "notify"
	Verify         Kind = "verify"
	Repair         Kind = "repair"
	PrepareSources Kind = "prepare_sources"
	Transcode      Kind = "transcode"
	ImportVOD      Kind = "import_vod"
	QualityMap     Kind = "quality_map"
	Clip           Kind = "clip"
)

type State string

const (
	Pending    State = "pending"
	Paused     State = "paused" // held intentionally across application restarts
	Running    State = "running"
	Cancelling State = "cancelling" // cancellation requested while the worker is still stopping
	Done       State = "done"
	Failed     State = "failed"
)

type Job struct {
	ID             string    `json:"id"`
	Kind           Kind      `json:"kind"`
	RecordID       string    `json:"record_id,omitempty"`
	Body           string    `json:"body,omitempty"`
	EndState       string    `json:"end_state,omitempty"`
	EndReason      string    `json:"end_reason,omitempty"`
	State          State     `json:"state"`
	Attempts       int       `json:"attempts"`
	Priority       int       `json:"priority,omitempty"`
	Due            time.Time `json:"due"`
	LeaseUntil     time.Time `json:"lease_until,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	LastError      string    `json:"last_error,omitempty"`
	ResolvedAt     time.Time `json:"resolved_at,omitempty"`
	ResolvedReason string    `json:"resolved_reason,omitempty"`
}

type Queue struct {
	mu    sync.Mutex
	dir   string
	items map[string]Job
	now   func() time.Time
}

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func validJob(j Job) error {
	if !safeID.MatchString(j.ID) {
		return errors.New("invalid job identifier")
	}
	if j.Kind != Finalize && j.Kind != Notify && j.Kind != Verify && j.Kind != Repair && j.Kind != PrepareSources && j.Kind != Transcode && j.Kind != ImportVOD && j.Kind != QualityMap && j.Kind != Clip {
		return errors.New("invalid job kind")
	}
	if len(j.Body) > 128*1024 {
		return errors.New("job body is too large")
	}
	return nil
}

func Open(base string) (*Queue, error) {
	dir := filepath.Join(base, "jobs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	q := &Queue{dir: dir, items: make(map[string]Job), now: time.Now}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		if f.IsDir() || !safeID.MatchString(strings.TrimSuffix(f.Name(), ".json")) {
			return nil, fmt.Errorf("invalid task file: %s", f.Name())
		}
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return nil, err
		}
		var j Job
		if err = json.Unmarshal(raw, &j); err != nil {
			return nil, fmt.Errorf("corrupt task %s: %w", f.Name(), err)
		}
		if err = validJob(j); err != nil {
			return nil, err
		}
		if j.ID+".json" != f.Name() {
			return nil, fmt.Errorf("job identity mismatch: %s", f.Name())
		}
		if j.State == Running || j.State == Cancelling {
			// Crashed running work resumes. A durable cancellation request
			// must never restart its FFmpeg process after a crash.
			if j.State == Cancelling {
				j.State = Failed
				j.LastError = "Остановлено пользователем"
			} else {
				j.State = Pending
			}
			j.LeaseUntil = time.Time{}
			if err = q.save(j); err != nil {
				return nil, err
			}
		}
		q.items[j.ID] = j
	}
	return q, nil
}

func (q *Queue) save(j Job) error {
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(q.dir, j.ID+".json"), raw, 0600)
}
func (q *Queue) Enqueue(job Job) (bool, error) {
	if err := validJob(job); err != nil {
		return false, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if existing, exists := q.items[job.ID]; exists {
		if existing.Kind != job.Kind || existing.RecordID != job.RecordID {
			return false, errors.New("job id belongs to another task")
		}
		return false, nil
	}
	now := q.now()
	job.State = Pending
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Due.IsZero() {
		job.Due = now
	}
	if err := q.save(job); err != nil {
		return false, err
	}
	q.items[job.ID] = job
	return true, nil
}

// IsMedia returns true for jobs requiring the single heavy-processing slot.
func IsMedia(kind Kind) bool {
	return kind == Finalize || kind == Repair || kind == PrepareSources || kind == Transcode || kind == Verify || kind == ImportVOD || kind == QualityMap || kind == Clip
}

// User priorities take precedence. Within one priority, prefer finishing
// live recordings and fetching time-sensitive archives over conversions.
func mediaRank(k Kind) int {
	switch k {
	case Finalize:
		return 3
	case ImportVOD:
		return 2
	case Repair, PrepareSources:
		return 1
	default:
		return 0
	}
}

func mediaLess(a, b Job) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if mediaRank(a.Kind) != mediaRank(b.Kind) {
		return mediaRank(a.Kind) > mediaRank(b.Kind)
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// SortMedia applies the same scheduling order as ClaimMedia to pending work.
func SortMedia(list []Job) {
	sort.Slice(list, func(i, j int) bool { return mediaLess(list[i], list[j]) })
}

// ClaimMedia selects from ALL CPU/disk-intensive kinds under one lock. In
// particular, a finalizer may not silently jump ahead of a higher priority
// transcode merely because it has its own polling goroutine.
func (q *Queue) ClaimMedia(lease time.Duration) (Job, bool, error) {
	return q.claim("", lease, true)
}

func (q *Queue) Claim(kind Kind, lease time.Duration) (Job, bool, error) {
	return q.claim(kind, lease, false)
}

func (q *Queue) claim(kind Kind, lease time.Duration, media bool) (Job, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	var due []Job
	var notifyPending []Job
	for _, j := range q.items {
		if media {
			if !IsMedia(j.Kind) || j.State != Pending || j.Due.After(now) {
				continue
			}
		} else if j.Kind != kind || j.State != Pending {
			continue
		} else if kind == Notify && j.Due.After(now) {
			// Preserve Telegram notification order across exponential backoff:
			// an earlier not-yet-due notification blocks later ones.
			notifyPending = append(notifyPending, j)
			continue
		} else if j.Due.After(now) {
			continue
		}
		due = append(due, j)
	}
	if len(due) == 0 {
		return Job{}, false, nil
	}
	if kind == Notify && !media {
		due = append(due, notifyPending...)
	}
	sort.Slice(due, func(i, k int) bool {
		if media || kind == Finalize || kind == Repair || kind == PrepareSources || kind == Transcode {
			return mediaLess(due[i], due[k])
		}
		if due[i].CreatedAt.Equal(due[k].CreatedAt) {
			return due[i].ID < due[k].ID
		}
		return due[i].CreatedAt.Before(due[k].CreatedAt)
	})
	job := due[0]
	if job.Due.After(now) {
		return Job{}, false, nil
	}
	job.State = Running
	job.Attempts++
	job.UpdatedAt = now
	job.LeaseUntil = now.Add(lease)
	if err := q.save(job); err != nil {
		return Job{}, false, err
	}
	q.items[job.ID] = job
	return job, true, nil
}

func (q *Queue) Get(id string) (Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.items[id]
	if !ok {
		return Job{}, os.ErrNotExist
	}
	return j, nil
}

// RemoveFinished removes only the operation inspected by the caller. A retry
// or a new operation with the same ID must not be deleted in its place.
func (q *Queue) RemoveFinished(expected Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	job, ok := q.items[expected.ID]
	if !ok {
		return os.ErrNotExist
	}
	if job != expected || (job.State != Failed && job.State != Done) {
		return errors.New("Состояние задачи изменилось")
	}
	if err := os.Remove(filepath.Join(q.dir, job.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(q.items, job.ID)
	return nil
}

func (q *Queue) Complete(id string) error {
	return q.transition(id, func(j *Job) error {
		if j.State != Running {
			return errors.New("завершение задачи без активного обработчика или после отмены")
		}
		j.State = Done
		j.LastError = ""
		j.LeaseUntil = time.Time{}
		return nil
	})
}
func (q *Queue) Retry(id string, cause error, delay time.Duration, maxAttempts int) error {
	if cause == nil {
		return errors.New("missing failure cause")
	}
	return q.transition(id, func(j *Job) error {
		if j.State != Running {
			return errors.New("невозможно повторить завершённую или отменяемую задачу")
		}
		j.LastError = cause.Error()
		if len(j.LastError) > 320 {
			j.LastError = j.LastError[:320]
		}
		if maxAttempts > 0 && j.Attempts >= maxAttempts {
			j.State = Failed
		} else {
			j.State = Pending
			j.Due = q.now().Add(delay)
		}
		j.LeaseUntil = time.Time{}
		return nil
	})
}

// RequeueWithBody lets a user explicitly retry a failed media conversion
// with updated processing settings (for example, NVENC after a copy-mode
// SPS/PPS mismatch). Only finalization jobs may replace their payload.
func (q *Queue) RequeueWithBody(id, body string) error {
	if len(body) == 0 || len(body) > 128*1024 || !json.Valid([]byte(body)) {
		return errors.New("invalid finalization settings")
	}
	return q.transition(id, func(j *Job) error {
		if j.Kind != Finalize || j.State != Failed {
			return errors.New("можно повторить только завершившуюся ошибкой обработку")
		}
		j.Body = body
		j.State = Pending
		j.Due = q.now()
		j.ResolvedAt = time.Time{}
		j.ResolvedReason = ""
		j.LastError = ""
		j.LeaseUntil = time.Time{}
		return nil
	})
}

func (q *Queue) Requeue(id string) error {
	return q.transition(id, func(j *Job) error {
		if j.State == Running || j.State == Cancelling || j.State == Done || j.State == Paused || (j.State == Pending && j.Kind != Notify) {
			return errors.New("повтор доступен только для задачи с ошибкой; ожидающая задача уже в очереди")
		}
		j.State = Pending
		j.Due = q.now()
		j.ResolvedAt = time.Time{}
		j.ResolvedReason = ""
		j.LastError = ""
		j.LeaseUntil = time.Time{}
		return nil
	})
}
func (q *Queue) transition(id string, fn func(*Job) error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.items[id]
	if !ok {
		return os.ErrNotExist
	}
	if err := fn(&j); err != nil {
		return err
	}
	j.UpdatedAt = q.now()
	if err := q.save(j); err != nil {
		return err
	}
	q.items[id] = j
	return nil
}
func (q *Queue) List() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.items))
	for _, j := range q.items {
		out = append(out, j)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].CreatedAt.After(out[k].CreatedAt) })
	return out
}

// PausePending and ResumePending are durable operator decisions. A running
// FFmpeg process is never paused in-place: only work waiting for the media
// worker can be held, avoiding half-written outputs and stalled leases.
func (q *Queue) PausePending(id string) error {
	return q.transition(id, func(j *Job) error {
		if !IsMedia(j.Kind) || j.State != Pending {
			return errors.New("можно приостановить только ожидающую медиаоперацию")
		}
		j.State = Paused
		j.LeaseUntil = time.Time{}
		return nil
	})
}

func (q *Queue) ResumePending(id string) error {
	return q.transition(id, func(j *Job) error {
		if !IsMedia(j.Kind) || j.State != Paused {
			return errors.New("задача не находится на паузе")
		}
		j.State = Pending
		j.Due = q.now()
		return nil
	})
}

// RequestCancel is durable. Pending work stops immediately; active work
// becomes cancelling until its process exits. Repeated requests are safe.
// The caller signals the running context after persisting this state.
func (q *Queue) RequestCancel(id string) error {
	return q.transition(id, func(j *Job) error {
		if !IsMedia(j.Kind) && j.Kind != Verify {
			return errors.New("нельзя отменить эту задачу")
		}
		switch j.State {
		case Pending, Paused:
			j.State = Failed
			j.LastError = "Остановлено пользователем"
			j.LeaseUntil = time.Time{}
		case Running:
			j.State = Cancelling
			j.LastError = "Останавливаем обработчик…"
		case Cancelling, Failed:
			// Idempotent, useful after a lost HTTP response.
		case Done:
			return errors.New("задача уже завершена")
		default:
			return errors.New("неизвестное состояние задачи")
		}
		return nil
	})
}

// Cancel permanently fails a pending or running finalization without deleting
// its source media; users can requeue it later. The caller must signal a
// running FFmpeg process before invoking Cancel.
func (q *Queue) Cancel(id string) error {
	return q.transition(id, func(j *Job) error {
		if !IsMedia(j.Kind) || j.State == Done {
			return errors.New("нельзя отменить завершённую задачу или уведомление")
		}
		j.State = Failed
		j.LastError = "Остановлено пользователем"
		j.LeaseUntil = time.Time{}
		return nil
	})
}
func (q *Queue) SetPriority(id string, priority int) error {
	if priority < -10 || priority > 10 {
		return errors.New("приоритет должен быть от -10 до 10")
	}
	return q.transition(id, func(j *Job) error {
		if (j.Kind != Finalize && j.Kind != Repair && j.Kind != PrepareSources && j.Kind != Transcode) || (j.State != Pending && j.State != Paused) {
			return errors.New("приоритет можно менять только у ожидающей задачи обработки")
		}
		j.Priority = priority
		return nil
	})
}

// ResolveRecordFailures acknowledges existing failed media operations without
// deleting their durable records or changing the health of the video itself.
// A fresh failure after acknowledgement is a new problem. Passing kinds
// limits automatic resolution to verification/repair-related operations.
func (q *Queue) ResolveRecordFailures(recordID, reason string, kinds ...Kind) (int, error) {
	if !safeID.MatchString(recordID) || (reason != "manual" && reason != "verified" && reason != "repaired") {
		return 0, errors.New("invalid processing-issue resolution")
	}
	allowed := make(map[Kind]bool, len(kinds))
	for _, k := range kinds {
		allowed[k] = true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := make([]string, 0)
	for id, job := range q.items {
		if job.RecordID == recordID && job.State == Failed && job.ResolvedAt.IsZero() &&
			!strings.HasPrefix(job.LastError, "Остановлено пользователем") &&
			(len(allowed) == 0 || allowed[job.Kind]) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	resolved := 0
	for _, id := range ids {
		job := q.items[id]
		job.ResolvedAt = q.now().UTC()
		job.ResolvedReason = reason
		// Preserve UpdatedAt: it represents the actual processing attempt.
		if err := q.save(job); err != nil {
			return resolved, err
		}
		q.items[id] = job
		resolved++
	}
	return resolved, nil
}

// ResolveFailure supports historical/orphaned operations without a record.
func (q *Queue) ResolveFailure(id string) error {
	if !safeID.MatchString(id) {
		return errors.New("invalid job identifier")
	}
	return q.transition(id, func(job *Job) error {
		if job.State != Failed || strings.HasPrefix(job.LastError, "Остановлено пользователем") {
			return errors.New("можно закрыть только ошибку обработки")
		}
		if job.ResolvedAt.IsZero() {
			job.ResolvedAt = q.now().UTC()
			job.ResolvedReason = "manual"
		}
		return nil
	})
}
