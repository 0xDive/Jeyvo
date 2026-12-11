package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/postprocess"
)

// Discarding a failed output is intentionally separate from automatic storage
// cleanup. These files can be large and could contain the only usable video;
// only a deliberate two-step action with all original capture parts present
// may unlink ONE file. Untracked media and parts are never eligible.
type unverifiedDiscardPlan struct {
	Token    string
	Expires  time.Time
	Root     string
	Relative string
	File     os.FileInfo
	Sources  []unverifiedSource
}
type unverifiedSource struct {
	Path string
	File os.FileInfo
}
type UnverifiedDiscardPreview struct {
	Token       string    `json:"token"`
	Relative    string    `json:"path"`
	Bytes       int64     `json:"bytes"`
	SourceCount int       `json:"source_count"`
	SourceBytes int64     `json:"source_bytes"`
	Expires     time.Time `json:"expires_at"`
	Warning     string    `json:"warning"`
}

func locateUnverifiedSources(root, relative string) (string, os.FileInfo, []unverifiedSource, error) {
	if relative == "" || filepath.IsAbs(relative) || strings.ContainsRune(relative, '\x00') {
		return "", nil, nil, errors.New("неверный относительный путь")
	}
	name := filepath.Base(relative)
	idx := rejectedOutputName.FindStringIndex(name)
	if idx == nil || idx[0] == 0 || idx[1] != len(name) {
		return "", nil, nil, errors.New("это не диагностический .unverified MP4")
	}
	path := filepath.Join(root, relative)
	safe, ok := storageRel(root, path)
	if !ok || safe != filepath.Clean(relative) || !safeStorageParents(root, path) {
		return "", nil, nil, errors.New("путь за пределами безопасной папки записей")
	}
	current, err := os.Lstat(path)
	if err != nil {
		return "", nil, nil, err
	}
	if !current.Mode().IsRegular() || current.Size() <= 0 {
		return "", nil, nil, errors.New("диагностический файл — не обычный MP4")
	}
	stem := filepath.Join(filepath.Dir(path), name[:idx[0]])
	partsFolder := stem + " - parts"
	folderInfo, err := os.Lstat(partsFolder)
	if err != nil || !folderInfo.IsDir() || folderInfo.Mode()&os.ModeSymlink != 0 || !safeStorageParents(root, filepath.Join(partsFolder, "часть 01.ts")) {
		return "", nil, nil, errors.New("папка исходных частей не найдена или небезопасна; удаление запрещено")
	}
	paths, err := postprocess.FindArchivedParts(partsFolder)
	if err != nil {
		return "", nil, nil, errors.New("полная последовательность исходных частей недоступна; удаление запрещено")
	}
	if len(paths) == 0 {
		return "", nil, nil, errors.New("нет исходных частей")
	}
	sources := make([]unverifiedSource, 0, len(paths))
	for _, part := range paths {
		if !safeStorageParents(root, part) {
			return "", nil, nil, errors.New("небезопасный путь исходного файла")
		}
		stat, err := os.Lstat(part)
		if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 {
			return "", nil, nil, errors.New("исходная часть недоступна")
		}
		if os.SameFile(stat, current) {
			return "", nil, nil, errors.New("диагностический файл является исходной частью")
		}
		sources = append(sources, unverifiedSource{Path: part, File: stat})
	}
	return path, current, sources, nil
}

func (m *Manager) previewUnverifiedDiscard(relative string) (UnverifiedDiscardPreview, error) {
	if m.storageBusy() {
		return UnverifiedDiscardPreview{}, errors.New("Обработка видео ещё активна; дождитесь завершения или остановите задачу")
	}
	data := m.store.read()
	root, err := filepath.Abs(data.Settings.RecordingsDir)
	if err != nil || data.Settings.RecordingsDir == "" {
		return UnverifiedDiscardPreview{}, errors.New("папка записей недоступна")
	}
	file, info, sources, err := locateUnverifiedSources(root, relative)
	if err != nil {
		return UnverifiedDiscardPreview{}, err
	}
	// A failed output is NEVER eligible when it is referenced from history.
	for _, rec := range data.Recordings {
		for _, part := range append(append([]Part{}, rec.Files...), rec.SourceFiles...) {
			if sameFilePath(part.Path, file) {
				return UnverifiedDiscardPreview{}, errors.New("файл зарегистрирован в истории — удалите его через карточку записи")
			}
		}
	}
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		return UnverifiedDiscardPreview{}, err
	}
	plan := unverifiedDiscardPlan{Token: hex.EncodeToString(key), Expires: time.Now().Add(5 * time.Minute), Root: root, Relative: relative, File: info, Sources: sources}
	m.storageMu.Lock()
	m.unverifiedPlan = &plan
	m.storageMu.Unlock()
	preview := UnverifiedDiscardPreview{Token: plan.Token, Relative: relative, Bytes: info.Size(), SourceCount: len(sources), Expires: plan.Expires, Warning: "Удаление безвозвратное. Исходные части останутся; их читаемость не гарантируется. Если это единственная пригодная копия, не удаляйте файл."}
	for _, src := range sources {
		preview.SourceBytes += src.File.Size()
	}
	return preview, nil
}

func (m *Manager) discardUnverified(token string) (string, error) {
	m.storageMu.Lock()
	plan := m.unverifiedPlan
	m.unverifiedPlan = nil // one-time, including on all failures
	m.storageMu.Unlock()
	if plan == nil || token == "" || token != plan.Token || time.Now().After(plan.Expires) {
		return "", errors.New("подтверждение устарело; повторите проверку")
	}
	m.store.actionsMu.Lock()
	defer m.store.actionsMu.Unlock()
	if m.storageBusy() {
		return "", errors.New("обработка сейчас активна; удаление отменено")
	}
	data := m.store.read()
	root, err := filepath.Abs(data.Settings.RecordingsDir)
	if err != nil || root != plan.Root {
		return "", errors.New("папка записей изменилась")
	}
	path, info, sources, err := locateUnverifiedSources(root, plan.Relative)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, plan.File) || info.Size() != plan.File.Size() || !info.ModTime().Equal(plan.File.ModTime()) {
		return "", errors.New("файл был изменён после подтверждения")
	}
	if len(sources) != len(plan.Sources) {
		return "", errors.New("набор исходных частей изменился")
	}
	if !slices.EqualFunc(sources, plan.Sources, func(a, b unverifiedSource) bool {
		return a.Path == b.Path && os.SameFile(a.File, b.File) && a.File.Size() == b.File.Size() && a.File.ModTime().Equal(b.File.ModTime())
	}) {
		return "", errors.New("исходные части изменились после подтверждения")
	}
	for _, rec := range data.Recordings {
		for _, part := range append(append([]Part{}, rec.Files...), rec.SourceFiles...) {
			if sameFilePath(part.Path, path) {
				return "", errors.New("файл находится в истории")
			}
		}
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("не удалось удалить диагностический MP4: %w", err)
	}
	m.logDiagnostic("warning", "storage", "", "", "unverified_discard", "По явному подтверждению удалён непроверенный MP4 %s (%s). Исходные части сохранены", filepath.Base(path), humanBytes(info.Size()))
	return plan.Relative, nil
}
