package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A rejected container is a diagnostic artifact, never a recording. Keeping
// one is useful; accumulating another multi-gigabyte copy on every retry is
// not. The original capture parts remain the source of truth.
var rejectedOutputName = regexp.MustCompile(`(?i)\.unverified(?:-[0-9]+)?\.(?:mp4|mov)$`)

func isRejectedOutput(path string) bool { return rejectedOutputName.MatchString(filepath.Base(path)) }

func firstRejectedOutput(target string) (string, error) {
	ext := filepath.Ext(target)
	if ext == "" {
		return "", nil
	}
	stem := strings.TrimSuffix(filepath.Base(target), ext)
	// Prefer the first artifact, but detect -2/-3 from older releases even
	// if the user already removed the original .unverified file.
	folder := filepath.Dir(target)
	names, err := os.ReadDir(folder)
	if err != nil {
		return "", err
	}
	prefix := strings.ToLower(stem + ".unverified")
	suffix := strings.ToLower(ext)
	found := ""
	for _, entry := range names {
		name := strings.ToLower(entry.Name())
		if name != prefix+suffix && !(strings.HasPrefix(name, prefix+"-") && strings.HasSuffix(name, suffix) && isRejectedOutput(entry.Name())) {
			continue
		}
		candidate := filepath.Join(folder, entry.Name())
		stat, err := os.Lstat(candidate)
		if err != nil {
			return "", err
		}
		if !stat.Mode().IsRegular() {
			return "", fmt.Errorf("небезопасный диагностический файл %s", candidate)
		}
		if name == prefix+suffix {
			return candidate, nil
		}
		if found == "" {
			found = candidate
		}
	}
	return found, nil
}

// quarantineUnverifiedOnce preserves the first failed output. On subsequent
// attempts the NEW rejected output is redundant, and may be discarded only if
// every recorded source part still exists and is a separate regular file.
// This helper must never be called for user-uploaded media or unknown sources.
func quarantineUnverifiedOnce(target string, sources []string) (path string, duplicate bool, err error) {
	existing, err := firstRejectedOutput(target)
	if err != nil {
		return "", false, err
	}
	if existing == "" {
		path, err = quarantineUnverified(target)
		return path, false, err
	}
	if len(sources) == 0 {
		return "", false, errors.New("исходные части неизвестны — новый диагностический файл сохранён")
	}
	targetStat, err := os.Lstat(target)
	if err != nil {
		return "", false, err
	}
	if !targetStat.Mode().IsRegular() {
		return "", false, errors.New("небезопасный итоговый файл")
	}
	for _, src := range sources {
		if sameFilePath(src, target) || sameFilePath(src, existing) {
			return "", false, errors.New("источник совпадает с диагностическим результатом")
		}
		info, e := os.Lstat(src)
		if e != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return "", false, fmt.Errorf("источник %q недоступен; подозрительный результат оставлен на месте", src)
		}
		if os.SameFile(targetStat, info) {
			return "", false, errors.New("итоговый файл является жёсткой ссылкой на исходник")
		}
	}
	if err := os.Remove(target); err != nil {
		return "", false, err
	}
	return existing, true, nil
}
