package app

// The library trash keeps video files on their original volume and makes
// deletion reversible. It is intentionally NOT the operating-system recycle
// bin: its manifest survives crashes and is handled before workers start.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/jobs"
)

type trashEntry struct {
	Record    Record         `json:"record"`
	Root      string         `json:"root"`
	CreatedAt time.Time      `json:"created_at"`
	Moves     []deletionMove `json:"moves"`
	Purging   bool           `json:"purging,omitempty"` // deletion was durably committed
}

type trashInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	Bytes     int64     `json:"bytes"`
	Files     int       `json:"files"`
	Purging   bool      `json:"purging,omitempty"`
}

func (s *Store) trashDir() string           { return filepath.Join(filepath.Dir(s.file), "trash") }
func (s *Store) trashFile(id string) string { return filepath.Join(s.trashDir(), historyFileName(id)) }

func (s *Store) loadTrash(id string) (trashEntry, error) {
	var item trashEntry
	if id == "" || len(id) > 256 || strings.ContainsAny(id, "/\\\x00") {
		return item, os.ErrNotExist
	}
	raw, err := os.ReadFile(s.trashFile(id))
	if err != nil {
		return item, err
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return item, err
	}
	if item.Record.ID != id || len(item.Moves) == 0 {
		return item, errors.New("повреждённая запись корзины")
	}
	return item, nil
}
func (s *Store) listTrash() []trashInfo {
	files, err := os.ReadDir(s.trashDir())
	if err != nil {
		return []trashInfo{}
	}
	var items []trashInfo
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(s.trashDir(), f.Name()))
		if e != nil {
			continue
		}
		var t trashEntry
		if json.Unmarshal(raw, &t) != nil || t.Record.ID == "" || historyFileName(t.Record.ID) != f.Name() {
			continue
		}
		items = append(items, trashInfo{ID: t.Record.ID, Name: t.Record.Name, Title: t.Record.Title, CreatedAt: t.CreatedAt, Bytes: t.Record.Bytes, Files: len(t.Moves), Purging: t.Purging})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	if items == nil {
		return []trashInfo{}
	}
	return items
}

func (a *API) trashRecording(id string) (string, error) {
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	state := a.store.read()
	var rec *Record
	for i := range state.Recordings {
		if state.Recordings[i].ID == id {
			rec = &state.Recordings[i]
			break
		}
	}
	if rec == nil {
		return "", os.ErrNotExist
	}
	if err := a.mayRemoveRecord(*rec); err != nil {
		return "", err
	}
	if len(rec.Files) == 0 {
		return "", errors.New("У записи нет файлов. Используйте удаление только из списка")
	}
	root, err := filepath.Abs(rootForRecord(*rec, state.Settings))
	if err != nil {
		return "", err
	}
	if _, err = os.Stat(root); err != nil {
		return "", err
	}
	if _, err = os.ReadFile(a.store.trashFile(id)); err == nil {
		return "", errors.New("Запись уже находится в корзине")
	}
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	var rnd [12]byte
	if _, err = rand.Read(rnd[:]); err != nil {
		return "", err
	}
	stageDir := filepath.Join(root, ".jeyvo-trash", hex.EncodeToString(rnd[:]))
	entry := trashEntry{Record: *rec, Root: root, CreatedAt: time.Now().UTC()}
	files, err := removableRecordFiles(*rec, root)
	if err != nil {
		return "", fmt.Errorf("Нельзя переместить файл: %w", err)
	}
	for i, file := range files {
		entry.Moves = append(entry.Moves, deletionMove{From: file, Staged: filepath.Join(stageDir, fmt.Sprintf("%03d%s", i, filepath.Ext(file)))})
	}

	if err = os.MkdirAll(stageDir, 0700); err != nil {
		return "", err
	}
	if err = os.MkdirAll(a.store.trashDir(), 0700); err != nil {
		return "", err
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	// Write ahead: after any crash the manifest is available for recovery.
	if err = atomicfile.Write(a.store.trashFile(id), data, 0600); err != nil {
		return "", err
	}
	for _, m := range entry.Moves {
		if err = os.Rename(m.From, m.Staged); err != nil {
			if e := rollbackTrashFiles(entry); e != nil {
				return "", fmt.Errorf("Перемещение: %v; откат: %w", err, e)
			}
			_ = os.Remove(a.store.trashFile(id))
			return "", err
		}
	}
	if err = a.store.removeRecord(id); err != nil {
		if e := rollbackTrashFiles(entry); e != nil {
			return "", fmt.Errorf("История: %v; откат: %w", err, e)
		}
		_ = os.Remove(a.store.trashFile(id))
		return "", err
	}
	return "Запись перемещена в корзину", nil
}

func (a *API) mayRemoveRecord(rec Record) error {
	if rec.Status == "recording" || rec.Status == "finalizing" {
		return errors.New("Нельзя удалить запись во время захвата или обработки")
	}
	if a.manager != nil && a.manager.queue != nil {
		for _, j := range a.manager.queue.List() {
			if j.RecordID == rec.ID && (j.Kind == jobs.Repair || j.Kind == jobs.Finalize || j.Kind == jobs.Verify || j.Kind == jobs.Transcode) && (j.State == jobs.Pending || j.State == jobs.Running || j.State == jobs.Cancelling) {
				return errors.New("Запись ожидает обработки. Сначала отмените задачу")
			}
		}
	}
	return nil
}

// Check all destination paths *before* the first file is moved. Never overwrite
// user-created files and never follow symlinks/junctions in the recordings tree.
func validateRestorePath(path, root string) error {
	if !filepath.IsAbs(path) {
		return errors.New("не абсолютный путь")
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errors.New("путь вне папки записей")
	}
	parent := root
	for _, piece := range strings.Split(filepath.Dir(rel), string(os.PathSeparator)) {
		if piece == "." {
			continue
		}
		parent = filepath.Join(parent, piece)
		fi, e := os.Lstat(parent)
		if e != nil {
			return e
		}
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return errors.New("вложенная папка не является безопасным каталогом")
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("исходное имя файла уже занято")
	}
	if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func rollbackTrashFiles(t trashEntry) error {
	for _, move := range t.Moves {
		staged, err := os.Lstat(move.Staged)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !staged.Mode().IsRegular() {
			return errors.New("небезопасный файл корзины")
		}
		if err = validateRestorePath(move.From, t.Root); err != nil {
			return err
		}
		if err = os.Rename(move.Staged, move.From); err != nil {
			return err
		}
	}
	if len(t.Moves) > 0 {
		_ = os.Remove(filepath.Dir(t.Moves[0].Staged))
		_ = os.Remove(filepath.Dir(filepath.Dir(t.Moves[0].Staged)))
	}
	return nil
}
func (a *API) restoreTrash(id string) error {
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	t, err := a.store.loadTrash(id)
	if err != nil {
		return err
	}
	if t.Purging {
		return errors.New("Очистка корзины уже начата. Восстановление невозможно")
	}
	for _, r := range a.store.read().Recordings {
		if r.ID == id {
			return errors.New("Запись уже есть в истории")
		}
	}
	for _, move := range t.Moves {
		if err = validateRestorePath(move.From, t.Root); err != nil {
			return err
		}
		fi, e := os.Lstat(move.Staged)
		if e != nil {
			return fmt.Errorf("Часть корзины отсутствует: %w", e)
		}
		if !fi.Mode().IsRegular() {
			return errors.New("Небезопасный файл корзины")
		}
	}
	// Manifest remains valid through all crash windows. If the history insert
	// succeeded, startup recovery will complete any interrupted file renames.
	if err = a.store.addRecord(t.Record); err != nil {
		return err
	}
	if err = rollbackTrashFiles(t); err != nil {
		return fmt.Errorf("Восстановление будет продолжено после запуска: %w", err)
	}
	return os.Remove(a.store.trashFile(id))
}
func (a *API) purgeTrash(id string) error { return a.store.purgeTrash(id) }
func (s *Store) purgeTrash(id string) error {
	s.actionsMu.Lock()
	defer s.actionsMu.Unlock()
	t, err := s.loadTrash(id)
	if err != nil {
		return err
	}
	// Validate every staged entry before committing permanent deletion. A
	// tombstone persists the decision *before* removing the first staged file;
	// on restart recoverTrash resumes, rather than trying to restore a partial
	// collection with missing video parts.
	prefix := filepath.Join(t.Root, ".jeyvo-trash")
	for _, m := range t.Moves {
		rel, e := filepath.Rel(prefix, m.Staged)
		if e != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			return errors.New("небезопасный путь корзины")
		}
		if !safeStorageParents(t.Root, m.Staged) {
			return errors.New("небезопасная папка корзины")
		}
		fi, e := os.Lstat(m.Staged)
		if os.IsNotExist(e) && t.Purging {
			continue
		}
		if e != nil {
			return e
		}
		if !fi.Mode().IsRegular() {
			return errors.New("не обычный файл")
		}
	}
	if !t.Purging {
		// A write-ahead tombstone separates reversible trash from a deletion
		// which can no longer be rolled back. Do not resume on a failed write.
		t.Purging = true
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		if err = atomicfile.Write(s.trashFile(id), raw, 0600); err != nil {
			return err
		}
	}
	for _, m := range t.Moves {
		if e := os.Remove(m.Staged); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	if len(t.Moves) > 0 {
		_ = os.Remove(filepath.Dir(t.Moves[0].Staged))
		_ = os.Remove(prefix)
	}
	return os.Remove(s.trashFile(id))
}
func (s *Store) cleanupExpiredTrash(days int, now time.Time) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	removed := 0
	for _, item := range s.listTrash() {
		if !item.CreatedAt.IsZero() && now.Sub(item.CreatedAt) >= time.Duration(days)*24*time.Hour {
			if err := s.purgeTrash(item.ID); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}

// After removeRecord commits, a crash may leave some videos at the original
// path and others in staging. Repair this state before exposing the trash.
// We refuse unexpected paths and symlinks rather than silently losing files.
func finishInterruptedTrashMove(t trashEntry) error {
	base := filepath.Join(t.Root, ".jeyvo-trash")
	for _, move := range t.Moves {
		rel, err := filepath.Rel(base, move.Staged)
		if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return errors.New("небезопасный путь корзины")
		}
		parent := filepath.Dir(move.Staged)
		for _, dir := range []string{base, parent} {
			fi, err := os.Lstat(dir)
			if err != nil {
				return err
			}
			if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
				return errors.New("каталог корзины не является безопасным")
			}
		}
		if fi, err := os.Lstat(move.Staged); err == nil {
			if !fi.Mode().IsRegular() {
				return errors.New("в корзине не обычный файл")
			}
			if _, e := os.Lstat(move.From); e == nil {
				return fmt.Errorf("конфликт при восстановлении корзины: %s", move.From)
			} else if !os.IsNotExist(e) {
				return e
			}
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		original, err := validateDeletePath(move.From, t.Root)
		if err != nil {
			return fmt.Errorf("недоступен исходный файл: %w", err)
		}
		if err := os.Rename(original, move.Staged); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) recoverTrash() error {
	items, err := os.ReadDir(s.trashDir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, r := range s.data.Recordings {
		present[r.ID] = true
	}
	for _, f := range items {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(s.trashDir(), f.Name()))
		if e != nil {
			return e
		}
		var entry trashEntry
		if e = json.Unmarshal(raw, &entry); e != nil {
			return fmt.Errorf("повреждена корзина: %w", e)
		}
		if entry.Record.ID == "" || f.Name() != historyFileName(entry.Record.ID) {
			return errors.New("повреждён идентификатор корзины")
		}
		if entry.Purging {
			if present[entry.Record.ID] {
				return errors.New("корзина помечена на окончательное удаление, но запись ещё в истории")
			}
			if e = s.purgeTrash(entry.Record.ID); e != nil {
				return fmt.Errorf("завершение очистки корзины: %w", e)
			}
			continue
		}
		if present[entry.Record.ID] {
			if e = rollbackTrashFiles(entry); e != nil {
				return fmt.Errorf("восстановление корзины: %w", e)
			}
			if e = os.Remove(filepath.Join(s.trashDir(), f.Name())); e != nil {
				return e
			}
		} else {
			// Crash after history commit, but before all file moves.
			// Finish staging remaining originals so the Trash tab can restore
			// the *whole* recording, not an incomplete subset.
			if e = finishInterruptedTrashMove(entry); e != nil {
				return fmt.Errorf("незавершённый перенос в корзину: %w", e)
			}
		}
	}
	return nil
}

// Sweep only opted-in trash, never live recordings. The default of zero days
// disables automatic deletion. A failed sweep is logged and retried later.
func (m *Manager) sweepTrashPeriodically(ctx context.Context) {
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		days := m.store.read().Settings.TrashRetentionDays
		if days > 0 {
			if count, err := m.store.cleanupExpiredTrash(days, time.Now()); err != nil {
				m.logEvent("warning", "Корзина: %v", err)
			} else if count > 0 {
				m.logEvent("info", "Корзина: удалено старых записей: %d", count)
			}
		}
		if count, err := m.sweepOldScratch(ctx); err != nil {
			m.logDiagnostic("warning", "system", "", "", "scratch_cleanup", "Очистка служебных списков: %v", err)
		} else if count > 0 {
			m.logDiagnostic("info", "system", "", "", "scratch_cleanup", "Удалено устаревших служебных списков: %d", count)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
