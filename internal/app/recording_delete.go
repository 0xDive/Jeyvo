package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/jobs"
)

// Recording deletion never accepts a filesystem path from the HTTP client.
// Journalled same-volume renames make disk deletion recoverable if the app
// terminates between moving video files and updating its history index.
type deletionMove struct {
	From   string `json:"from"`
	Staged string `json:"staged"`
}
type deletionJournal struct {
	Detached  bool
	Committed bool
	RecordID  string         `json:"record_id"`
	Root      string         `json:"root"`
	Moves     []deletionMove `json:"moves"`
}

func (s *Store) removeRecord(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := -1
	for i := range s.data.Recordings {
		if s.data.Recordings[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return os.ErrNotExist
	}
	previous := s.data.Recordings[index]
	historyFile := filepath.Join(s.historyDir, historyFileName(id))
	s.data.Recordings = append(s.data.Recordings[:index:index], s.data.Recordings[index+1:]...)
	// The old state.json snapshot may still contain the record if a process
	// crashes. Remove the history document BEFORE writing the updated snapshot.
	if err := os.Remove(historyFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.data.Recordings = append(s.data.Recordings, Record{})
		copy(s.data.Recordings[index+1:], s.data.Recordings[index:])
		s.data.Recordings[index] = previous
		return err
	}
	if err := s.persistLocked(); err != nil {
		s.data.Recordings = append(s.data.Recordings, Record{})
		copy(s.data.Recordings[index+1:], s.data.Recordings[index:])
		s.data.Recordings[index] = previous
		if restoreErr := s.saveRecordLocked(previous); restoreErr != nil {
			return fmt.Errorf("сохранение истории: %w (откат: %v)", err, restoreErr)
		}
		return err
	}
	return nil
}

// Only inspect storage when opening the delete dialog. A library page
// should not need to access every recording's disk or network share.
func recordingFileIssue(rec Record, settings Settings) string {
	if len(rec.Files) == 0 {
		return "missing"
	}
	root := rootForRecord(rec, settings)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "offline"
	}
	missing := 0
	for _, part := range rec.Files {
		if _, err := validateDeletePath(part.Path, root); errors.Is(err, os.ErrNotExist) {
			missing++
		} else if err != nil {
			return "unavailable"
		}
	}
	switch missing {
	case 0:
		return ""
	case len(rec.Files):
		return "missing"
	default:
		return "partial"
	}
}

func (a *API) deleteRecording(id, mode, token string) (string, error) {
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	state := a.store.read()
	rec, ok := findRecordByID(state.Recordings, id)
	if !ok || id == "" || strings.ContainsAny(id, "/\\\x00") {
		return "", os.ErrNotExist
	}
	if err := a.mayRemoveRecord(rec); err != nil {
		return "", err
	}
	var err error
	var msg string
	if mode == "history" && token == "" {
		// Backwards-compatible, explicit metadata-only request.
		msg = "Карточка удалена из медиатеки. Файлы не изменены"
		err = a.store.removeRecord(id)
	} else {
		plan, e := a.recordRemoval(state, rec)
		if e != nil {
			return "", e
		}
		files, e := plan.paths()
		if e != nil {
			return "", e
		}
		if token == "" {
			// Old clients never displayed a preview of discovered fragments.
			if len(rec.Files) == 0 {
				return "", staleRemoval
			}
			legacy, e := removableRecordFiles(rec, plan.Root)
			if e != nil {
				return "", fmt.Errorf("Файлы недоступны: %w", e)
			}
			known := map[string]bool{}
			for _, file := range legacy {
				known[file] = true
			}
			for _, file := range files {
				if !known[file] && filepath.Base(filepath.Dir(file)) != ".recovery" {
					return "", staleRemoval
				}
			}
		} else if token != plan.Token {
			return "", staleRemoval
		}
		switch mode {
		case "history":
			if len(files) != 0 {
				return "", staleRemoval
			}
			msg = "Карточка удалена. Файлов на диске не найдено"
			err = a.store.removeRecord(id)
		case "trash":
			if len(files) == 0 {
				return "", staleRemoval
			}
			msg, err = a.trashRecordingLocked(&rec, plan.Root, files)
		case "disk":
			if len(files) == 0 {
				return "", staleRemoval
			}
			msg, err = a.deleteFilesLocked(plan.Root, id, files, false, func() error { return a.store.removeRecord(id) })
		default:
			return "", errors.New("Недопустимый способ удаления")
		}
	}
	if err == nil {
		if e := a.removeFinishedJobs(id); e != nil {
			msg += ". Не удалось очистить историю задач, обновите «Обработку»"
		}
	}
	return msg, err
}

func (a *API) removeFinishedJobs(id string) error {
	if a.manager == nil || a.manager.queue == nil {
		return nil
	}
	for _, job := range a.manager.queue.List() {
		if job.RecordID == id && jobs.IsMedia(job.Kind) && (job.State == jobs.Done || job.State == jobs.Failed) {
			if err := a.manager.queue.RemoveFinished(job); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *API) deleteFilesLocked(root, id string, files []string, detached bool, commit func() error) (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	stagingDir := filepath.Join(root, ".jeyvo-deleting", hex.EncodeToString(random[:]))
	if err := os.MkdirAll(stagingDir, 0700); err != nil {
		return "", err
	}
	if !safeStorageParents(root, filepath.Join(stagingDir, "entry")) {
		return "", errors.New("Небезопасный путь временной папки")
	}
	journal := deletionJournal{RecordID: id, Root: root, Detached: detached}
	for i, file := range files {
		journal.Moves = append(journal.Moves, deletionMove{From: file, Staged: filepath.Join(stagingDir, fmt.Sprintf("%03d%s", i, filepath.Ext(file)))})
	}
	journalsDir := filepath.Join(filepath.Dir(a.store.file), "deletions")
	if err := os.MkdirAll(journalsDir, 0700); err != nil {
		return "", err
	}
	journalPath := filepath.Join(journalsDir, hex.EncodeToString(random[:])+".json")
	content, err := json.Marshal(journal)
	if err != nil {
		return "", err
	}
	if err := atomicfile.Write(journalPath, content, 0600); err != nil {
		return "", err
	}
	// A failed move rolls back everything already moved, leaving history intact.
	for _, move := range journal.Moves {
		if err := os.Rename(move.From, move.Staged); err != nil {
			if rollbackErr := rollbackDeletion(journal); rollbackErr != nil {
				return "", fmt.Errorf("Перемещение не удалось: %v; ошибка отката: %w (журнал сохранён)", err, rollbackErr)
			}
			_ = os.Remove(journalPath)
			return "", fmt.Errorf("Не удалось подготовить удаление: %w", err)
		}
	}
	if detached {
		journal.Committed = true
		content, err = json.Marshal(journal)
		if err == nil {
			err = atomicfile.Write(journalPath, content, 0600)
		}
	} else {
		err = commit()
	}
	if err != nil {
		if rollbackErr := rollbackDeletion(journal); rollbackErr != nil {
			return "", fmt.Errorf("История не сохранена: %v; ошибка отката: %w (журнал сохранён)", err, rollbackErr)
		}
		_ = os.Remove(journalPath)
		return "", fmt.Errorf("История не сохранена, файлы возвращены: %w", err)
	}
	if err := finishDeletion(journal); err != nil {
		// On restart the journal is retried. Do not pretend physical deletion finished.
		return "Окончательная очистка файлов будет повторена при запуске", nil
	}
	_ = os.Remove(journalPath)
	if detached {
		return "Файлы удалены", nil
	}
	return "Запись и файлы удалены", nil
}

// A completed recording can retain metadata about temporary TS parts which
// the finalizer has already removed. Require all primary files to exist, but
// treat missing historical *source* parts as already cleaned up. Invalid
// paths, symlinks and files outside root are never ignored.
func removableRecordFiles(rec Record, root string) ([]string, error) {
	seen := make(map[string]bool, len(rec.Files)+len(rec.SourceFiles))
	files := make([]string, 0, len(rec.Files)+len(rec.SourceFiles))
	for _, part := range rec.Files {
		file, err := validateDeletePath(part.Path, root)
		if err != nil {
			return nil, err
		}
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	for _, part := range rec.SourceFiles {
		// Salvage preserves the original .part together with its checkpoint.
		// Never delete that evidence through ordinary media cleanup.
		if strings.HasSuffix(part.Path, ".part") {
			if err := capturePartSafe(part.Path, root); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			continue
		}
		file, err := validateDeletePath(part.Path, root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	for _, path := range recordSidecars(rec) {
		f, err := validateDeletePath(path, root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	// Include completed H.265 renditions in trash/permanent deletion, without
	// adopting unrelated files or following symlinks.
	variants, err := trackedRenditionFiles(rec, root)
	if err != nil {
		return nil, err
	}
	for _, file := range variants {
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	return files, nil
}

func validateDeletePath(path, root string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("ожидался абсолютный путь")
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".mp4" && ext != ".mov" && ext != ".ts" && ext != ".json" && ext != ".jsonl" {
		return "", errors.New("неподдерживаемое расширение")
	}
	return validateRegularPath(path, root)
}
func validateRegularPath(path, root string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("ожидался абсолютный путь")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, absolute)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errors.New("файл находится вне папки записей")
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("ожидался обычный файл, не папка или ссылка")
	}
	// Reject symlinks/reparse points in every component below the configured
	// recordings root. Do not compare canonical path strings: Windows can
	// normalize drive casing and extended-length path prefixes differently.
	walk := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		walk = filepath.Join(walk, part)
		info, e := os.Lstat(walk)
		if e != nil {
			return "", e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("путь содержит ссылку или junction")
		}
	}
	real, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	rel, err = filepath.Rel(realRoot, real)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errors.New("ссылка ведёт вне папки записей")
	}
	return absolute, nil
}

func rollbackDeletion(j deletionJournal) error {
	for i := len(j.Moves) - 1; i >= 0; i-- {
		m := j.Moves[i]
		if _, err := os.Lstat(m.Staged); err == nil {
			if _, err := os.Lstat(m.From); os.IsNotExist(err) {
				if err := os.Rename(m.Staged, m.From); err != nil {
					return err
				}
			} else if err == nil {
				return fmt.Errorf("путь уже занят: %s", m.From)
			} else {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	cleanupDeletionDirs(j)
	return nil
}
func cleanupDeletionDirs(j deletionJournal) {
	if len(j.Moves) == 0 {
		return
	}
	parent := filepath.Dir(j.Moves[0].Staged)
	_ = os.Remove(parent)
	_ = os.Remove(filepath.Dir(parent))
}
func finishDeletion(j deletionJournal) error {
	for _, m := range j.Moves {
		if err := os.Remove(m.Staged); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	cleanupDeletionDirs(j)
	cleanupBundleDirs(j.Root, j.Moves)
	return nil
}
func (s *Store) recoverDeletions() error {
	dir := filepath.Join(filepath.Dir(s.file), "deletions")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, rec := range s.data.Recordings {
		present[rec.ID] = true
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var j deletionJournal
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
		// Journals are kept in the private data directory, not supplied via API.
		if len(j.Moves) == 0 || j.RecordID == "" {
			return errors.New("invalid deletion journal")
		}
		if (j.Detached && !j.Committed) || (!j.Detached && present[j.RecordID]) {
			if err := rollbackDeletion(j); err != nil {
				return err
			}
		} else if err := finishDeletion(j); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}
