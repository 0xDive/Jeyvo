package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/jobs"
)

// NotificationRules are opt-in for new events. The previous start/end behavior
// is preserved when upgrading an installation from 4.10 or earlier.
type NotificationRules struct {
	Start           bool `json:"start"`
	End             bool `json:"end"`
	Reconnect       bool `json:"reconnect"`
	Recovery        bool `json:"recovery"`
	MissingSegments bool `json:"missing_segments"`
	DiskLow         bool `json:"disk_low"`
	Processing      bool `json:"processing"`
	ProbeErrors     bool `json:"probe_errors"`
	CooldownMinutes int  `json:"cooldown_minutes"`
	DiskAlertGB     int  `json:"disk_alert_gb"`
}

func defaultNotificationRules() NotificationRules {
	return NotificationRules{Start: true, End: true, DiskLow: true, CooldownMinutes: 15, DiskAlertGB: 5}
}

func validateNotificationRules(r NotificationRules) error {
	if r.CooldownMinutes < 1 || r.CooldownMinutes > 1440 {
		return errors.New("интервал уведомлений должен быть 1–1440 минут")
	}
	if r.DiskAlertGB < 0 || r.DiskAlertGB > 1024 {
		return errors.New("порог уведомлений о диске должен быть 0–1024 ГиБ")
	}
	return nil
}

func (r NotificationRules) allow(kind string) bool {
	switch kind {
	case "start":
		return r.Start
	case "end":
		return r.End
	case "reconnect":
		return r.Reconnect
	case "recovery":
		return r.Recovery
	case "missing":
		return r.MissingSegments
	case "disk":
		return r.DiskLow && r.DiskAlertGB > 0
	case "processing_done", "processing_failed":
		return r.Processing
	case "probe_error":
		return r.ProbeErrors
	case "backup_failure":
		return true // separate opt-in in backup policy, queued through existing delivery
	default:
		return false
	}
}

// AlertEntry contains metadata only. The outgoing text stays in the existing
// private jobs queue. The web API never exposes bot tokens or message bodies.
type AlertEntry struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	ChannelID string    `json:"channel_id,omitempty"`
	RecordID  string    `json:"record_id,omitempty"`
	State     string    `json:"state"`
}

type alertFile struct {
	Last           map[string]time.Time `json:"last"`
	DiskGeneration map[string]uint64    `json:"disk_generation,omitempty"`
	DiskOpen       map[string]bool      `json:"disk_open"`
	Recent         []AlertEntry         `json:"recent"`
}

type AlertJournal struct {
	mu   sync.Mutex
	path string
	data alertFile
	err  error
}

func newAlertJournal(dir string) *AlertJournal {
	j := &AlertJournal{path: filepath.Join(dir, "alert-state.json")}
	if raw, err := os.ReadFile(j.path); err == nil {
		if err := json.Unmarshal(raw, &j.data); err != nil {
			j.err = fmt.Errorf("журнал уведомлений повреждён: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		j.err = err
	}
	if j.data.Last == nil {
		j.data.Last = make(map[string]time.Time)
	}
	if j.data.DiskOpen == nil {
		j.data.DiskOpen = make(map[string]bool)
	}
	if j.data.DiskGeneration == nil {
		j.data.DiskGeneration = make(map[string]uint64)
	}
	if j.data.Recent == nil {
		j.data.Recent = []AlertEntry{}
	}
	return j
}

func alertKey(kind, scope string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + scope))
	return hex.EncodeToString(sum[:16])
}

func (j *AlertJournal) saveLocked() error {
	data, err := json.MarshalIndent(j.data, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(j.path, data, 0600)
}

func (j *AlertJournal) enqueue(q *jobs.Queue, kind, channelID, recordID, scope, text string, rules NotificationRules, now time.Time) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return false, j.err
	}
	if q == nil {
		return false, errors.New("очередь уведомлений недоступна")
	}
	if !rules.allow(kind) {
		return false, nil
	}
	key := alertKey(kind, scope)
	// Disk alerts are edge-triggered: do not re-send until free space recovers.
	if kind == "disk" && j.data.DiskOpen[key] {
		return false, nil
	}
	if last := j.data.Last[key]; !last.IsZero() && now.Sub(last) < time.Duration(rules.CooldownMinutes)*time.Minute {
		return false, nil
	}
	id := "notify_alert_" + kind + "_" + key[:16] + "_" + strconv.FormatInt(now.Unix()/60, 36)
	if kind == "disk" {
		id += "_" + strconv.FormatUint(j.data.DiskGeneration[key], 36)
	}
	if kind == "start" || kind == "end" {
		// Keep the IDs used before 4.11 for crash/restart idempotence.
		id = "notify_" + kind + "_" + recordID
	}
	wasQueued, err := q.Enqueue(jobs.Job{ID: id, Kind: jobs.Notify, RecordID: recordID, Body: text})
	if err != nil {
		return false, err
	}
	if !wasQueued {
		return false, nil
	}
	j.data.Last[key] = now.UTC()
	if kind == "disk" {
		j.data.DiskOpen[key] = true
	}
	j.data.Recent = append([]AlertEntry{{ID: id, Kind: kind, At: now.UTC(), ChannelID: channelID, RecordID: recordID}}, j.data.Recent...)
	if len(j.data.Recent) > 120 {
		j.data.Recent = j.data.Recent[:120]
	}
	// Cap persisted state even with thousands of transient records.
	if len(j.data.Last) > 2000 {
		cutoff := now.Add(-31 * 24 * time.Hour)
		for k, t := range j.data.Last {
			if t.Before(cutoff) {
				delete(j.data.Last, k)
			}
		}
		if len(j.data.Last) > 2000 {
			type kv struct {
				k string
				t time.Time
			}
			pairs := make([]kv, 0, len(j.data.Last))
			for k, t := range j.data.Last {
				pairs = append(pairs, kv{k, t})
			}
			sort.Slice(pairs, func(i, h int) bool { return pairs[i].t.After(pairs[h].t) })
			j.data.Last = make(map[string]time.Time)
			for _, p := range pairs[:2000] {
				j.data.Last[p.k] = p.t
			}
		}
	}
	if err := j.saveLocked(); err != nil {
		j.err = fmt.Errorf("сохранение уведомления: %w", err)
		return true, j.err
	}
	return true, nil
}

// Recover disk state only after the free-space margin has been restored.
func (j *AlertJournal) diskRecovered(scope string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return j.err
	}
	key := alertKey("disk", scope)
	if !j.data.DiskOpen[key] {
		return nil
	}
	delete(j.data.DiskOpen, key)
	delete(j.data.Last, key)
	j.data.DiskGeneration[key]++
	return j.saveLocked()
}

func (j *AlertJournal) snapshot(q *jobs.Queue) []AlertEntry {
	j.mu.Lock()
	entries := append([]AlertEntry(nil), j.data.Recent...)
	j.mu.Unlock()
	if entries == nil {
		return []AlertEntry{}
	}
	for i := range entries {
		entries[i].State = "unknown"
		if q != nil {
			if job, err := q.Get(entries[i].ID); err == nil {
				entries[i].State = string(job.State)
			}
		}
	}
	return entries
}

func (m *Manager) sendAlert(kind, channelID, recordID, scope, message string) {
	cfg := m.store.read()
	if !cfg.Settings.NotificationRules.allow(kind) || cfg.Settings.TelegramToken == "" || cfg.Settings.TelegramChatID == "" {
		return
	}
	for _, ch := range cfg.Channels {
		if ch.ID == channelID && ch.Profile.TelegramEnabled != nil && !*ch.Profile.TelegramEnabled {
			return
		}
	}
	if kind == "start" || kind == "end" {
		scope = recordID
	}
	if scope == "" {
		scope = channelID + ":" + recordID
	}
	// Prevent unbounded storage or Telegram sendMessage limits for malformed titles.
	message = redactDiagnostics(strings.TrimSpace(message))
	if len([]rune(message)) > 3500 {
		message = string([]rune(message)[:3500])
	}
	added, err := m.alerts.enqueue(m.queue, kind, channelID, recordID, scope, message, cfg.Settings.NotificationRules, time.Now())
	if err != nil {
		log.Printf("[warning] оповещение %s не поставлено в очередь: %v", kind, err)
		return
	}
	if added {
		m.logDiagnostic("info", "alert", channelID, recordID, kind, "Telegram: поставлено уведомление %s", kind)
	}
}

func (m *Manager) checkDiskAlerts() {
	m.checkDiskAlertsWith(availableDiskSpace)
}

func (m *Manager) checkDiskAlertsWith(space diskSpaceFunc) {
	data := m.store.read()
	rules := data.Settings.NotificationRules
	if !rules.allow("disk") || data.Settings.TelegramToken == "" || data.Settings.TelegramChatID == "" {
		return
	}
	roots := map[string]struct{}{}
	if data.Settings.RecordingsDir != "" {
		roots[filepath.Clean(data.Settings.RecordingsDir)] = struct{}{}
	}
	for _, ch := range data.Channels {
		if !ch.Enabled {
			continue
		}
		if ch.Profile.RecordingsDir != "" && (ch.Profile.TelegramEnabled == nil || *ch.Profile.TelegramEnabled) {
			roots[filepath.Clean(ch.Profile.RecordingsDir)] = struct{}{}
		}
	}
	threshold := uint64(rules.DiskAlertGB) << 30
	for root := range roots {
		free, err := space(root)
		if err != nil {
			continue
		}
		if free < threshold {
			m.sendAlert("disk", "", "", root, fmt.Sprintf("⚠️ Jeyvo: мало свободного места\nДиск: %s\nОсталось: %s\nПорог оповещения: %d ГиБ\nЗаписи не удаляются автоматически.", filepath.Base(root), humanBytes(int64(free)), rules.DiskAlertGB))
		} else if free >= threshold+(1<<30) {
			if err := m.alerts.diskRecovered(root); err != nil {
				log.Printf("[warning] сброс оповещения о диске: %v", err)
			}
		}
	}
}

// Notifications for media jobs respect the original per-recording opt-out.
func (m *Manager) alertProcessing(recordID string, succeeded bool, note string) {
	for _, rec := range m.store.read().Recordings {
		if rec.ID != recordID {
			continue
		}
		if rec.SuppressNotifications {
			return
		}
		kind, icon := "processing_failed", "⚠️"
		if succeeded {
			kind, icon = "processing_done", "✅"
		}
		message := fmt.Sprintf("%s Jeyvo: обработка %s — %s", icon, rec.Name, map[bool]string{true: "завершена", false: "ошибка"}[succeeded])
		if note != "" {
			message += "\n" + note
		}
		m.sendAlert(kind, rec.ChannelID, recordID, recordID+":"+kind, message)
		return
	}
}
