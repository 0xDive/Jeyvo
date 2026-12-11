package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/recorder"
)

// Runtime is the public JSON-compatible recorder status snapshot.
type Runtime = recorder.Runtime

type worker struct {
	channel  Channel // immutable identity and active session source
	cancel   context.CancelFunc
	liveOnce sync.Once
	live     *recorder.LiveConfig[Channel]
}

type Manager struct {
	requestStop     context.CancelFunc
	root            context.Context
	store           *Store
	client          *http.Client
	auth            *TwitchAuth
	eventsub        *eventSubService
	chatStatusMu    sync.RWMutex
	chatStatuses    map[string]ChatArchiveStatus
	hardware        *videoCapabilitiesCache
	mu              sync.RWMutex
	workers         map[string]*worker
	runtimes        map[string]Runtime
	wg              sync.WaitGroup
	recordLocks     map[string]*sync.Mutex
	queue           *jobs.Queue
	queueErr        error
	progressMu      sync.RWMutex
	progress        map[string]Progress
	jobRegistry     *jobs.Registry
	metrics         systemStats
	diagnostics     *EventJournal
	telemetry       *MetricHistory
	alerts          *AlertJournal
	backups         *BackupAutomation
	mediaBackups    *MediaBackups
	backgroundOnce  sync.Once
	storageMu       sync.Mutex
	storagePlan     *storageCleanupPlan
	unverifiedPlan  *unverifiedDiscardPlan
	pendingResumes  map[string]string // channel -> interrupted record, guarded by mu
	captureGate     *recorder.Gate[*worker]
	testProbe       func(context.Context, Channel) (StreamInfo, error)
	testChatCapture func(context.Context, Record, Channel) // deterministic live-chat lifecycle tests
	testFinalize    func(context.Context, *Record, Settings)
}

func newManager(ctx context.Context, store *Store, client *http.Client) *Manager {
	m := &Manager{root: ctx, store: store, client: client, hardware: newVideoCapabilitiesCache(filepath.Dir(store.file)), workers: make(map[string]*worker), runtimes: make(map[string]Runtime), chatStatuses: make(map[string]ChatArchiveStatus), recordLocks: make(map[string]*sync.Mutex), progress: make(map[string]Progress), jobRegistry: jobs.NewRegistry(), captureGate: newCaptureGate()}
	m.queue, m.queueErr = jobs.Open(filepath.Dir(store.file))
	m.diagnostics = newEventJournal(filepath.Dir(store.file))
	m.telemetry = newMetricHistory(filepath.Dir(store.file))
	m.alerts = newAlertJournal(filepath.Dir(store.file))
	m.backups = newBackupAutomation(filepath.Dir(store.file))
	m.mediaBackups = newMediaBackups(filepath.Dir(store.file))
	return m
}

// startBackgroundWorkers is called only after legacy state, media manifests,
// queue leases, and Twitch credentials are restored. Constructing a manager
// must never allow a consumer to race startup recovery.
func (m *Manager) startBackgroundWorkers() {
	m.backgroundOnce.Do(func() {
		if m.queueErr != nil || m.queue == nil {
			return
		}
		m.wg.Add(6)
		// A single dispatcher owns every heavy media job. Claiming a task
		// before acquiring a semaphore made idle tasks look "running" for
		// minutes and made priority across job kinds meaningless.
		go func() { defer m.wg.Done(); m.processMediaJobs(m.root) }()
		go func() { defer m.wg.Done(); m.deliverNotifications(m.root) }()
		go func() { defer m.wg.Done(); m.sweepTrashPeriodically(m.root) }()
		go func() { defer m.wg.Done(); m.runTelemetry(m.root) }()
		go func() { defer m.wg.Done(); m.backups.loop(m.root, m) }()
		go func() { defer m.wg.Done(); m.mediaBackups.loop(m.root, m.store) }()
	})
}

func (m *Manager) probeChannel(ctx context.Context, ch Channel) (StreamInfo, error) {
	if m.testProbe != nil {
		return m.testProbe(ctx, ch)
	}
	return probeWithAuth(ctx, m.client, ch, m.auth)
}

func (m *Manager) logEvent(level, fmtstr string, args ...any) {
	m.logDiagnostic(level, "general", "", "", "", fmtstr, args...)
}

// logDiagnostic keeps the legacy short event list while also emitting structured,
// redacted, bounded diagnostics for searching and exporting.
func (m *Manager) logDiagnostic(level, kind, channelID, recordID, code, fmtstr string, args ...any) {
	msg := redactDiagnostics(fmt.Sprintf(fmtstr, args...))
	log.Printf("[%s] %s", level, msg)
	m.store.appendEvent(level, msg)
	if err := m.diagnostics.Append(MonitorEvent{At: time.Now().UTC(), Level: level, Kind: kind, ChannelID: channelID, RecordID: recordID, Code: code, Message: msg}); err != nil {
		log.Printf("[warning] журнал диагностики недоступен: %v", err)
	}
}

// logJobDiagnostic emits a correlated event for new media jobs without
// exposing queue bodies, HLS URLs or FFmpeg secrets. Older event files may
// legitimately have no job_id and remain searchable by record_id.
func (m *Manager) logJobDiagnostic(level, kind, recordID, jobID, code, fmtstr string, args ...any) {
	msg := redactDiagnostics(fmt.Sprintf(fmtstr, args...))
	log.Printf("[%s] %s", level, msg)
	m.store.appendEvent(level, msg)
	if err := m.diagnostics.Append(MonitorEvent{At: time.Now().UTC(), Level: level, Kind: kind, RecordID: recordID, JobID: jobID, Code: code, Message: msg}); err != nil {
		log.Printf("[warning] журнал диагностики недоступен: %v", err)
	}
}

func (m *Manager) runTelemetry(ctx context.Context) {
	sample := func() {
		point := pointFromSnapshot(m.metrics.Snapshot(m))
		if err := m.telemetry.Add(point); err != nil {
			log.Printf("[warning] метрики не записаны: %v", err)
		}
	}
	sample()
	m.checkDiskAlerts()
	ticks := 0
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sample()
			ticks++
			if ticks%6 == 0 {
				m.checkDiskAlerts()
			}
		}
	}
}

func (m *Manager) sync() {
	data := m.store.read()
	desired := map[string]Channel{}
	for _, ch := range data.Channels {
		desired[ch.ID] = ch
	}
	m.mu.Lock()
	eventSubChanged := false
	for id, w := range m.workers {
		ch, ok := desired[id]
		if !ok || !ch.Enabled {
			// Only an explicit disable/delete ends an active recording.
			if twitchLoginFromChannel(w.channel) != "" {
				eventSubChanged = true
			}
			w.cancel()
			delete(m.workers, id)
			continue
		}
		previous := w.currentChannel()
		if !reflect.DeepEqual(previous, ch) {
			if twitchLoginFromChannel(previous) != twitchLoginFromChannel(ch) {
				eventSubChanged = true
			}
			// No worker restart, no HLS split, no new recording ID.
			// URL, quality and output changes apply at the next recording;
			// profile.chat_enabled is handled immediately by manageSessionChat.
			w.publishChannel(ch)
		}
	}
	for id, ch := range desired {
		if !ch.Enabled {
			if _, exists := m.workers[id]; !exists {
				m.runtimes[id] = Runtime{State: "paused", Detail: "Канал отключён"}
			}
			continue
		}
		if _, exists := m.workers[id]; !exists {
			if twitchLoginFromChannel(ch) != "" {
				eventSubChanged = true
			}
			ctx, cancel := context.WithCancel(m.root)
			w := &worker{channel: ch, cancel: cancel}
			w.liveConfig()
			m.workers[id] = w
			if m.recordLocks[id] == nil {
				m.recordLocks[id] = &sync.Mutex{}
			}
			m.runtimes[id] = Runtime{State: "waiting", Detail: "Ожидание первой проверки"}
			m.wg.Add(1)
			go func() { defer m.wg.Done(); m.runWorker(ctx, w) }()
		}
	}
	for id := range m.runtimes {
		if _, ok := desired[id]; !ok {
			delete(m.runtimes, id)
		}
	}
	m.mu.Unlock()
	m.captureGate.Signal()
	if eventSubChanged && m.eventsub != nil {
		m.eventsub.reconfigure()
	}
}

func (m *Manager) setStatus(w *worker, state, detail string, bytes int64, started *time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := w.channel.ID
	if m.workers[id] != w {
		return
	}
	r := m.runtimes[id]
	r.Transition(state, detail, bytes, started, time.Now())
	m.runtimes[id] = r
}

func (m *Manager) statuses() map[string]Runtime {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]Runtime{}
	now := time.Now()
	for id, st := range m.runtimes {
		out[id] = st.Display(now, 12*time.Second)
	}
	return out
}

func (m *Manager) forceCheck(id string) bool {
	m.mu.RLock()
	w, ok := m.workers[id]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	w.liveConfig().Wake()
	return true
}

func (m *Manager) setCooldownUntil(w *worker, until time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.channel.ID] != w {
		return
	}
	r := m.runtimes[w.channel.ID]
	r.SetRetryDeadline(until)
	m.runtimes[w.channel.ID] = r
}

func shortError(err error) string {
	s := err.Error()
	if len([]rune(s)) > 160 {
		return string([]rune(s)[:160]) + "…"
	}
	return s
}

func (m *Manager) sendMessage(id string, cfg Settings, text string) {
	if cfg.TelegramToken == "" || cfg.TelegramChatID == "" {
		return
	}
	if m.queue == nil {
		m.logEvent("warning", "Уведомление не поставлено в очередь: %v", m.queueErr)
		return
	}
	if _, err := m.queue.Enqueue(jobs.Job{ID: "notify_" + id, Kind: jobs.Notify, RecordID: id, Body: text}); err != nil {
		m.logEvent("warning", "Telegram: не удалось сохранить сообщение: %v", err)
	}
}

func stringsHasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func (m *Manager) wait() {
	m.wg.Wait()
	// Best-effort graceful drain. Undelivered messages remain on disk if
	// Telegram is offline; don't make shutdown wait indefinitely.
	m.flushNotificationsOnShutdown(2 * time.Second)
}

// finalizeParts is a legacy helper retained for compatibility tests. Keep
// sources regardless of the old checkbox: a muxer success cannot establish
// playback compatibility on every OS, and source deletion is always manual.
func (m *Manager) finalizeParts(rec *Record, settings Settings) {
	for i := range rec.Files {
		old := rec.Files[i]
		if !strings.HasSuffix(old.Path, ".ts") {
			continue
		}
		target := outputPathFor(old.Path, settings.OutputContainer)
		description := "перепаковка"
		if settings.VideoMode != VideoCopy && settings.VideoMode != "" {
			description = "GPU-кодирование"
		}
		m.logEvent("info", "%s: %s части %d из TS в %s", rec.Name, description, i+1, strings.ToUpper(settings.OutputContainer))
		var size int64
		var backend string
		var err error
		if settings.VideoMode == VideoCopy || settings.VideoMode == "" {
			size, err = remuxTS(old.Path, target, settings.OutputContainer)
		} else {
			size, backend, err = transcodeGPUCached(m.root, old.Path, target, settings, m.hardware)
		}
		if err != nil {
			msg := fmt.Sprintf("%s: %s", filepath.Base(old.Path), shortError(err))
			rec.RemuxErrors = append(rec.RemuxErrors, msg)
			m.logEvent("error", "%s: обработка не удалась, исходный TS сохранён: %s", rec.Name, msg)
			continue
		}
		rec.Files[i].Path = target
		rec.Files[i].Bytes = size
		rec.Bytes += size - old.Bytes
		if err := m.store.updateRecord(*rec); err != nil {
			// Do not delete the only source that the on-disk index still refers to.
			rec.Files[i] = old
			rec.Bytes -= size - old.Bytes
			msg := fmt.Sprintf("%s: не сохранить новый путь в истории: %s", filepath.Base(old.Path), shortError(err))
			rec.RemuxErrors = append(rec.RemuxErrors, msg)
			m.logEvent("error", "%s: %s", rec.Name, msg)
			continue
		}
		// Preserve even TS from the legacy helper. The user must explicitly
		// approve deletion through the verified source cleanup API.
		seen := false
		for _, source := range rec.SourceFiles {
			if sameFilePath(source.Path, old.Path) {
				seen = true
				break
			}
		}
		if !seen {
			rec.SourceFiles = append(rec.SourceFiles, old)
			if err := m.store.updateRecord(*rec); err != nil {
				m.logEvent("warning", "Исходный TS сохранён на диске, но не внесён в каталог: %v", err)
			}
		}
		if backend != "" {
			m.logEvent("info", "%s: кодирование %s завершено: %s (%s)", rec.Name, backend, filepath.Base(target), humanBytes(size))
		} else {
			m.logEvent("info", "%s: файл готов: %s (%s)", rec.Name, filepath.Base(target), humanBytes(size))
		}
	}
}

func (m *Manager) progressSnapshot() map[string]Progress {
	m.progressMu.RLock()
	defer m.progressMu.RUnlock()
	out := make(map[string]Progress, len(m.progress))
	for k, v := range m.progress {
		out[k] = v
	}
	return out
}
func (m *Manager) setJobProgress(id string, p Progress) {
	m.progressMu.Lock()
	m.progress[id] = p
	m.progressMu.Unlock()
}
func (m *Manager) clearJobProgress(id string) {
	m.progressMu.Lock()
	delete(m.progress, id)
	m.progressMu.Unlock()
}

func (m *Manager) cancelJob(id string) error {
	if m.queue == nil {
		return errors.New("очередь не готова")
	}
	// Persist the cancellation BEFORE signaling external processes. This
	// removes the "process not started, try again" race from the UI.
	job, err := m.queue.Get(id)
	if err != nil {
		return err
	}
	if err := m.queue.RequestCancel(id); err != nil {
		return err
	}
	if job.State == jobs.Pending && job.Kind == jobs.Finalize {
		m.markCancelledFinalization(job.RecordID)
	}
	if job.State == jobs.Running || job.State == jobs.Cancelling {
		m.jobRegistry.RequestCancel(id)
	}
	return nil
}
