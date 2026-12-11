package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/webdav"
)

type MediaBackupAttempt struct {
	Slot     string    `json:"slot"`
	When     time.Time `json:"when"`
	Snapshot string    `json:"snapshot,omitempty"`
	Error    string    `json:"error,omitempty"`
	Status   string    `json:"status"`
}
type MediaScheduleState struct {
	Slot          string               `json:"slot"`
	RetryCount    int                  `json:"retry_count"`
	LastTry       time.Time            `json:"last_try"`
	Attempts      []MediaBackupAttempt `json:"attempts"`
	AutoSnapshots []string             `json:"auto_snapshots"`
}

func validateMediaPolicy(p MediaBackupPolicy) error {
	if p.Keep < 0 || p.Keep > 30 || (p.Keep == 1) {
		return errors.New("количество поколений: от 2 до 30")
	}
	if p.Frequency != "" && p.Frequency != "daily" && p.Frequency != "weekly" {
		return errors.New("недопустимая частота медиакопий")
	}
	if p.Hour < 0 || p.Hour > 23 || p.Minute < 0 || p.Minute > 59 || p.Weekday < 0 || p.Weekday > 6 {
		return errors.New("некорректное время расписания")
	}
	if p.WebDAVURL != "" && !p.Encrypt {
		return errors.New("WebDAV требует шифрования медиатеки")
	}
	if p.WebDAVURL != "" {
		if _, err := webdav.NewClient(p.WebDAVURL, nil); err != nil {
			return err
		}
	}
	return nil
}
func (m *MediaBackups) loadSchedule() {
	raw, err := os.ReadFile(m.scheduleFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		m.lastError = "Не удалось прочитать расписание медиакопий"
		return
	}
	var s MediaScheduleState
	if len(raw) > 4<<20 || strictBackupJSON(raw, &s) != nil || len(s.AutoSnapshots) > 20000 || len(s.Attempts) > 500 || s.RetryCount < 0 || s.RetryCount > 3 {
		m.lastError = "Состояние расписания медиакопий повреждено; автоматический запуск приостановлен"
		m.schedule.RetryCount = 3
		m.schedule.Slot = time.Now().Format("2006-01-02")
		return
	}
	m.schedule = s
}
func (m *MediaBackups) saveScheduleLocked() error {
	raw, err := json.MarshalIndent(m.schedule, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(m.scheduleFile, raw, 0600)
}
func mediaSlotTime(now time.Time, p MediaBackupPolicy) (string, bool) {
	if !p.Enabled {
		return "", false
	}
	local := now.Local()
	if p.Frequency == "weekly" && int(local.Weekday()) != p.Weekday {
		return "", false
	}
	if local.Hour() < p.Hour || (local.Hour() == p.Hour && local.Minute() < p.Minute) {
		return "", false
	}
	slot := fmt.Sprintf("%s/%02d:%02d", local.Format("2006-01-02"), p.Hour, p.Minute)
	return slot, true
}
func (m *MediaBackups) loop(ctx context.Context, store *Store) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	m.scheduleOnce(ctx, store, time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.scheduleOnce(ctx, store, now)
		}
	}
}
func (m *MediaBackups) scheduleOnce(ctx context.Context, store *Store, now time.Time) {
	m.mu.Lock()
	p := m.policy
	slot, due := mediaSlotTime(now, p)
	if !due || m.running {
		m.mu.Unlock()
		return
	}
	previous := m.schedule
	if slot != m.schedule.Slot {
		m.schedule.Slot = slot
		m.schedule.RetryCount = 0
		m.schedule.LastTry = time.Time{}
	}
	if m.schedule.RetryCount >= 3 || (!m.schedule.LastTry.IsZero() && now.Sub(m.schedule.LastTry) < 30*time.Minute) {
		m.mu.Unlock()
		return
	}
	m.schedule.RetryCount++
	m.schedule.LastTry = now
	m.schedule.Attempts = append(m.schedule.Attempts, MediaBackupAttempt{Slot: slot, When: now.UTC(), Status: "started"})
	if len(m.schedule.Attempts) > 100 {
		m.schedule.Attempts = m.schedule.Attempts[len(m.schedule.Attempts)-100:]
	}
	if err := m.saveScheduleLocked(); err != nil {
		m.schedule = previous
		m.lastError = "Не удалось сохранить расписание: " + err.Error()
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	if err := m.launchMode(ctx, store, "", true, slot); err != nil {
		m.finishSchedule(slot, "", err)
	}
}
func (m *MediaBackups) finishSchedule(slot, id string, runErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.schedule.Attempts) - 1; i >= 0; i-- {
		a := &m.schedule.Attempts[i]
		if a.Slot == slot && a.Status == "started" {
			if runErr == nil {
				a.Status = "success"
				a.Snapshot = id
			} else {
				a.Status = "failed"
				a.Error = redactDiagnostics(runErr.Error())
			}
			break
		}
	}
	// Do not retry a successful slot.
	if runErr == nil && m.schedule.Slot == slot {
		m.schedule.RetryCount = 3
	}
	if err := m.saveScheduleLocked(); err != nil {
		m.lastError = "Не удалось сохранить историю медиакопий: " + err.Error()
	}
}
func (m *MediaBackups) recordAutoSnapshotAndRotate(repo, id string, keep int) error {
	if keep == 0 {
		keep = 7
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range m.schedule.AutoSnapshots {
		if name == id {
			return nil
		}
	}
	m.schedule.AutoSnapshots = append(m.schedule.AutoSnapshots, id)
	if err := m.saveScheduleLocked(); err != nil {
		return err
	}
	// Rotation is intentionally limited to snapshot IDs in our own registry.
	// Unregistered/manual snapshots and content-addressed objects are untouched.
	ids := append([]string(nil), m.schedule.AutoSnapshots...)
	sort.Strings(ids)
	if len(ids) <= keep {
		return nil
	}
	obsolete := ids[:len(ids)-keep]
	// Remove the references BEFORE deleting so a crash can only retain extra files.
	m.schedule.AutoSnapshots = append([]string(nil), ids[len(ids)-keep:]...)
	if err := m.saveScheduleLocked(); err != nil {
		return err
	}
	for _, old := range obsolete {
		if !mediaSnapshotName.MatchString(old) {
			return errors.New("неверный ID автоматического снимка")
		}
		target := filepath.Join(repo, "snapshots", old)
		info, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("подмена автоматического снимка")
		}
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	return nil
}
