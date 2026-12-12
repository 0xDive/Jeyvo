// Package storageaudit inspects the recordings filesystem without depending on
// application state or deleting user media. Only expired, verified FFmpeg
// concat-list files are eligible for automated scratch cleanup.
package storageaudit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxFiles = 100000
const maxFindings = 600

var scratchListName = regexp.MustCompile(`^\.jeyvo-concat-[0-9]{1,16}\.txt$`)
var errScanLimit = errors.New("достигнут предел сканирования")

type Finding struct {
	RemovalID  string `json:"removal_id,omitempty"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	RecordID   string `json:"record_id,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Detail     string `json:"detail"`
	CanDiscard bool   `json:"can_discard,omitempty"`
}
type Inventory struct {
	Root                  string    `json:"root"`
	ScannedAt             time.Time `json:"scanned_at"`
	FreeBytes             uint64    `json:"free_bytes"`
	FreeAvailable         bool      `json:"free_available"`
	ReserveBytes          uint64    `json:"reserve_bytes"`
	TotalBytes            int64     `json:"total_bytes"`
	ManagedBytes          int64     `json:"managed_bytes"`
	TrashBytes            int64     `json:"trash_bytes"`
	DeletingBytes         int64     `json:"deleting_bytes"`
	UntrackedBytes        int64     `json:"untracked_bytes"`
	RecoverableBytes      int64     `json:"recoverable_bytes"`
	ScratchBytes          int64     `json:"scratch_bytes"`
	OtherBytes            int64     `json:"other_bytes"`
	FilesScanned          int       `json:"files_scanned"`
	MissingCount          int       `json:"missing_count"`
	MismatchCount         int       `json:"mismatch_count"`
	OutsideRootRecords    int       `json:"outside_root_records"`
	VerificationVerified  int       `json:"verification_verified"`
	VerificationBasic     int       `json:"verification_basic"`
	VerificationFailed    int       `json:"verification_failed"`
	VerificationUnchecked int       `json:"verification_unchecked"`
	Findings              []Finding `json:"findings"`
	Warnings              []string  `json:"warnings"`
	Partial               bool      `json:"partial"`
}
type ExpectedFile struct {
	RecordID string
	Bytes    int64
	Primary  bool
}
type ScratchCandidate struct {
	Path     string
	Size     int64
	Modified time.Time
}

// VerificationCounts carries the application's durable per-record verification state.
type VerificationCounts struct {
	Verified  int
	Basic     int
	Failed    int
	Unchecked int
}

// ScanInput describes a point-in-time snapshot. Paths and ownership are
// resolved by the application, while this package owns filesystem traversal.
// Callback checks are read-only: Scan must never repair/delete media.
type ScanInput struct {
	Root                string
	ReserveBytes        uint64
	FreeBytes           uint64
	FreeAvailable       bool
	Expected            map[string]ExpectedFile
	ActiveRecords       map[string]bool
	SourceAliases       map[string]bool
	OutsideRootRecords  int
	Verification        VerificationCounts
	IsRejectedOutput    func(path string) bool
	CheckRejectedOutput func(root, relative string) (sourceCount int, safeToDiscard bool)
}

func Relative(root, file string) (string, bool) {
	if root == "" || file == "" || !filepath.IsAbs(file) {
		return "", false
	}
	rel, err := filepath.Rel(root, filepath.Clean(file))
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return rel, true
}

func IsScratchList(path string) bool { return scratchListName.MatchString(filepath.Base(path)) }
func isMediaFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".mov", ".ts", ".mkv", ".webm", ".m4a", ".aac":
		return true
	}
	return false
}
func isRecoverableFile(rel string) bool {
	path := filepath.ToSlash(rel)
	base := strings.ToLower(filepath.Base(rel))
	return strings.HasPrefix(path, ".jeyvo/") || strings.Contains(path, "/.jeyvo/") ||
		strings.HasSuffix(base, ".part") || strings.HasSuffix(base, ".partial.mp4") ||
		strings.HasSuffix(base, ".joining.mp4") || strings.HasSuffix(base, ".joining.mov") ||
		(strings.Contains(path, " - parts/") && isMediaFile(base))
}
func pushFinding(out *Inventory, row Finding) {
	if len(out.Findings) < maxFindings {
		out.Findings = append(out.Findings, row)
	}
}

func SafeParents(root, path string) bool {
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, ok := Relative(root, path)
	if !ok {
		return false
	}
	base, err := os.Lstat(root)
	if err != nil || !base.IsDir() || base.Mode()&os.ModeSymlink != 0 {
		return false
	}
	current := root
	parts := strings.Split(rel, string(os.PathSeparator))
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		fi, err := os.Lstat(current)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func Scan(ctx context.Context, input ScanInput) (Inventory, error) {
	root, err := filepath.Abs(input.Root)
	if err != nil || input.Root == "" {
		return Inventory{}, errors.New("не задана папка записей")
	}
	result := Inventory{
		Root: root, ScannedAt: time.Now().UTC(), Findings: []Finding{}, Warnings: []string{},
		ReserveBytes: input.ReserveBytes, FreeBytes: input.FreeBytes, FreeAvailable: input.FreeAvailable,
	}
	rootStat, err := os.Lstat(root)
	if os.IsNotExist(err) {
		result.Warnings = append(result.Warnings, "Папка записей пока не существует")
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !rootStat.IsDir() || rootStat.Mode()&os.ModeSymlink != 0 {
		return result, errors.New("папка записей должна быть обычным каталогом")
	}
	expected := input.Expected
	outside := input.OutsideRootRecords
	result.OutsideRootRecords = outside
	result.VerificationVerified = input.Verification.Verified
	result.VerificationBasic = input.Verification.Basic
	result.VerificationFailed = input.Verification.Failed
	result.VerificationUnchecked = input.Verification.Unchecked
	duplicateSourceAliases := input.SourceAliases
	activeRecords := input.ActiveRecords
	present := make(map[string]bool, len(expected))
	visitedEntries := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == root {
			return nil
		}
		// The scan limit includes directories to prevent an unbounded walk, but
		// FilesScanned reports actual regular files (not directories).
		visitedEntries++
		if visitedEntries > maxFiles {
			return errScanLimit
		}
		rel, _ := filepath.Rel(root, path)
		if entry.Type()&os.ModeSymlink != 0 {
			pushFinding(&result, Finding{Kind: "unsafe", Path: rel, Detail: "Символическая ссылка пропущена"})
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		stat, e := entry.Info()
		if e != nil {
			return e
		}
		if !stat.Mode().IsRegular() {
			return nil
		}
		result.FilesScanned++
		size := stat.Size()
		if duplicateSourceAliases[filepath.Clean(path)] {
			present[filepath.Clean(path)] = true
			return nil // accounted for by the original capture file
		}
		result.TotalBytes += size
		if exp, found := expected[filepath.Clean(path)]; found {
			present[filepath.Clean(path)] = true
			result.ManagedBytes += size
			if exp.Primary && exp.Bytes > 0 && size != exp.Bytes {
				result.MismatchCount++
				pushFinding(&result, Finding{Kind: "size_mismatch", Path: rel, Bytes: size, RecordID: exp.RecordID, Detail: fmt.Sprintf("Размер %d Б, ожидалось %d Б", size, exp.Bytes)})
			}
			return nil
		}
		slash := filepath.ToSlash(rel)
		switch {
		case strings.HasPrefix(slash, ".jeyvo-trash/"):
			result.TrashBytes += size
		case strings.HasPrefix(slash, ".jeyvo-deleting/"):
			result.DeletingBytes += size
		case strings.HasSuffix(slash, ".json") && strings.Contains(slash, "/.recovery/"):
			result.OtherBytes += size
		case isRecoverableFile(rel):
			result.RecoverableBytes += size
			pushFinding(&result, Finding{Kind: "recoverable", Path: rel, Bytes: size, Detail: "Части записи или незавершённая обработка"})
		case IsScratchList(path):
			result.ScratchBytes += size
			pushFinding(&result, Finding{Kind: "scratch", Path: rel, Bytes: size, Detail: "Служебный текстовый список; очистка только по сроку хранения"})
		case input.IsRejectedOutput != nil && input.IsRejectedOutput(path):
			result.UntrackedBytes += size
			item := Finding{Kind: "failed_output", Path: rel, Bytes: size}
			if input.CheckRejectedOutput != nil {
				sourceCount, safe := input.CheckRejectedOutput(root, rel)
				if safe {
					item.CanDiscard = true
					item.Detail = fmt.Sprintf("Непроверенный итоговый файл; исходных частей: %d. Можно отдельно подтвердить удаление", sourceCount)
				}
			}
			if !item.CanDiscard {
				item.Detail = "Неудачная сборка; исходные части не подтверждены. Не удаляйте, пока не восстановите запись"
			}
			pushFinding(&result, item)
		case isMediaFile(path):
			result.UntrackedBytes += size
			pushFinding(&result, Finding{Kind: "untracked", Path: rel, Bytes: size, Detail: "Видео или аудио не найдено в истории. Не удаляется автоматически"})
		default:
			result.OtherBytes += size
		}
		return nil
	})
	if errors.Is(err, errScanLimit) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		result.Partial = true
		result.Warnings = append(result.Warnings, "Сканирование прервано по лимиту. Итоговый размер неполный")
	} else if err != nil {
		return result, err
	}
	for path, item := range expected {
		if present[path] || !item.Primary {
			continue
		}
		// Do not alert on a moving/actively recording output. The caller can
		// refresh the inventory after the recording/finalizer has settled.
		if activeRecords[item.RecordID] {
			continue
		}
		if _, ok := Relative(root, path); !ok {
			continue
		}
		stat, e := os.Lstat(path)
		if e == nil && stat.Mode().IsRegular() {
			continue
		} // partial walk
		result.MissingCount++
		rel, _ := filepath.Rel(root, path)
		msg := "Файл отсутствует"
		if e == nil {
			msg = "Файл заменён ссылкой или другим типом файла"
		}
		pushFinding(&result, Finding{Kind: "missing", Path: rel, RecordID: item.RecordID, Detail: msg})
	}
	sort.SliceStable(result.Findings, func(i, j int) bool {
		weight := map[string]int{"missing": 0, "size_mismatch": 1, "unsafe": 2, "failed_output": 3, "untracked": 4, "recoverable": 5, "scratch": 5}
		a, b := weight[result.Findings[i].Kind], weight[result.Findings[j].Kind]
		if a != b {
			return a < b
		}
		return result.Findings[i].Path < result.Findings[j].Path
	})
	if len(result.Findings) >= maxFindings {
		result.Warnings = append(result.Warnings, "Показаны только первые 600 находок")
	}
	if outside > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%d записей используют другие исторические папки; их объём не включён", outside))
	}
	return result, nil
}

func FindOldScratch(ctx context.Context, root string, days int, now time.Time) ([]ScratchCandidate, error) {
	if days <= 0 {
		return nil, nil
	}
	stat, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() || stat.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("небезопасная папка записей")
	}
	var files []ScratchCandidate
	n := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n++
		if n > maxFiles {
			return errScanLimit
		}
		if path == root {
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".jeyvo-trash", ".jeyvo-deleting":
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !IsScratchList(path) {
			return nil
		}
		stat, e := entry.Info()
		if e != nil {
			return e
		}
		if stat.ModTime().After(now.Add(-time.Duration(days) * 24 * time.Hour)) {
			return nil
		}
		files = append(files, ScratchCandidate{Path: path, Size: stat.Size(), Modified: stat.ModTime()})
		return nil
	})
	return files, err
}

func RemoveScratchCandidate(root string, c ScratchCandidate, days int, now time.Time) error {
	if !IsScratchList(c.Path) || !SafeParents(root, c.Path) {
		return errors.New("небезопасный путь служебного списка")
	}
	stat, err := os.Lstat(c.Path)
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Size() != c.Size || !stat.ModTime().Equal(c.Modified) {
		return errors.New("служебный список был изменён")
	}
	if days <= 0 || stat.ModTime().After(now.Add(-time.Duration(days)*24*time.Hour)) {
		return errors.New("файл ещё не подлежит очистке")
	}
	return os.Remove(c.Path)
}
