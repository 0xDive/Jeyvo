package postprocess

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// EventLogger is the application's existing diagnostic logging signature.
// Logging remains optional so that file operations can be tested in isolation.
type EventLogger func(level, format string, args ...any)

func warn(log EventLogger, format string, args ...any) {
	if log != nil {
		log("warning", format, args...)
	}
}

// SameFilePath compares file names using the case rules of the host platform.
// Inode identity is deliberately separate: two hard links have different names.
func SameFilePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ArchiveSources publishes capture originals beside a completed recording.
// It reuses existing links to the same inode and never overwrites other data.
// A source already in the visible directory must never be removed.
func ArchiveSources(paths []string, stem string, log EventLogger) []string {
	published := append([]string(nil), paths...)
	folder := stem + " - sources"
	if err := ensurePublicationDirectory(folder); err != nil {
		warn(log, "Не удалось создать папку исходников %s: %v", folder, err)
		return published
	}
	for i, source := range paths {
		target := filepath.Join(folder, fmt.Sprintf("source %02d%s", i+1, filepath.Ext(source)))
		original, err := os.Lstat(source)
		if err != nil || !original.Mode().IsRegular() {
			warn(log, "Исходник оставлен во временной папке %s: файл недоступен или не является обычным", source)
			continue
		}
		if SameFilePath(source, target) {
			published[i] = target
			continue
		}
		if err := os.Link(source, target); err != nil {
			existing, dstErr := os.Lstat(target)
			if dstErr != nil || !existing.Mode().IsRegular() || !os.SameFile(original, existing) {
				warn(log, "Исходник оставлен во временной папке %s: %v", source, err)
				continue
			}
		}
		published[i] = target
		if err := os.Remove(source); err != nil {
			warn(log, "Не удалось очистить временный исходник %s: %v", source, err)
		}
	}
	return published
}

// RecoveryPublication is a prepared, not yet committed change to recovery
// locations. A caller must persist Paths in the history before calling Commit.
// Rollback removes only links created by StageRecovery (not preexisting files).
type RecoveryPublication struct {
	Original []string
	Paths    []string
	Created  []string
	Complete bool
}

// StageRecovery prepares visible hard links for unfinished or unrecoverable
// recording parts, but retains the originals until history is durable. A .part
// with its checkpoint must stay at its original path as one recovery unit.
func StageRecovery(stem string, sources []string, log EventLogger) (RecoveryPublication, error) {
	result := RecoveryPublication{
		Original: append([]string(nil), sources...),
		Paths:    append([]string(nil), sources...),
		Complete: true,
	}
	folder := stem + " - parts"
	if err := ensurePublicationDirectory(folder); err != nil {
		return result, err
	}
	for i, source := range sources {
		if strings.HasSuffix(source, ".part") {
			result.Complete = false
			continue
		}
		ext := filepath.Ext(source)
		if ext == "" {
			ext = ".bin"
		}
		target := filepath.Join(folder, fmt.Sprintf("часть %02d%s", i+1, ext))
		original, err := os.Lstat(source)
		if err != nil || !original.Mode().IsRegular() {
			warn(log, "Часть %s недоступна, исходный путь в истории сохранён: %v", source, err)
			result.Complete = false
			continue
		}
		if SameFilePath(source, target) {
			continue
		}
		if existing, err := os.Lstat(target); err == nil {
			if !existing.Mode().IsRegular() || !os.SameFile(original, existing) {
				warn(log, "Не перезаписываем чужой файл %s; часть осталась в %s", target, source)
				result.Complete = false
				continue
			}
		} else if !os.IsNotExist(err) {
			warn(log, "Не удалось проверить %s: %v; исходная часть сохранена", target, err)
			result.Complete = false
			continue
		} else if err := os.Link(source, target); err != nil {
			warn(log, "Файл %s сохранён на прежнем месте: %v", source, err)
			result.Complete = false
			continue
		} else {
			result.Created = append(result.Created, target)
		}
		result.Paths[i] = target
	}
	return result, nil
}

// Rollback is safe after a failed history update. It never removes preexisting
// links and refuses to remove a newly created name if its inode has changed.
func (p RecoveryPublication) Rollback() {
	for _, path := range p.Created {
		var src string
		for i, saved := range p.Paths {
			if SameFilePath(saved, path) {
				src = p.Original[i]
				break
			}
		}
		if src == "" {
			continue
		}
		srcInfo, err1 := os.Lstat(src)
		dstInfo, err2 := os.Lstat(path)
		if err1 == nil && err2 == nil && srcInfo.Mode().IsRegular() && dstInfo.Mode().IsRegular() && os.SameFile(srcInfo, dstInfo) {
			_ = os.Remove(path)
		}
	}
}

// Commit removes previous working names only after the new paths were saved.
func (p RecoveryPublication) Commit(log EventLogger) {
	for i, source := range p.Original {
		if SameFilePath(source, p.Paths[i]) {
			continue
		}
		if err := os.Remove(source); err != nil {
			warn(log, "Не удалось очистить часть %s: %v", source, err)
		}
		_ = os.Remove(filepath.Dir(source))
	}
}

// Refuse a symlinked publication folder: it must not silently redirect
// a recording into an unrelated location on the same filesystem.
func ensurePublicationDirectory(folder string) error {
	if err := os.MkdirAll(folder, 0750); err != nil {
		return err
	}
	info, err := os.Lstat(folder)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("папка публикации не является каталогом: %s", folder)
	}
	return nil
}
