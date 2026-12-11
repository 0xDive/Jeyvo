package postprocess

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Archived capture files have historical names such as "часть 01.ts",
// "part-0001.mp4" and "source 01.ts". Only numbered, consecutive and
// homogeneous parts can be used for reconstruction. Arbitrary videos in an
// archive are deliberately not adopted.
var numberedSourceName = regexp.MustCompile(`(?i)^(?:часть\s+|part[-_ ]?|source\s+)([0-9]+)\.(ts|mp4)$`)

type numberedSource struct {
	number uint64
	path   string
}

// FindNumberedParts returns all parts of the requested format in playback
// order. Other media formats are ignored for CLI use, but an unknown filename
// of the requested format, a duplicate number or a missing part is an error.
func FindNumberedParts(folder, extension string) ([]string, error) {
	extension = strings.ToLower(extension)
	if extension != ".ts" && extension != ".mp4" {
		return nil, fmt.Errorf("неподдерживаемый формат частей %q", extension)
	}
	return scanNumberedParts(folder, extension)
}

// FindArchivedParts recognizes either legacy TS or MP4 archives, but refuses
// mixed input even when one of the two sequences would be complete. This is
// used before automatic repair or deleting an unverified output.
func FindArchivedParts(folder string) ([]string, error) {
	return scanNumberedParts(folder, "")
}

func scanNumberedParts(folder, requested string) ([]string, error) {
	directory, err := os.Lstat(folder)
	if err != nil {
		return nil, err
	}
	if !directory.IsDir() || directory.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("каталог частей не является обычным каталогом")
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	parts := make([]numberedSource, 0, len(entries))
	format := requested
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".ts" && ext != ".mp4" || (requested != "" && ext != requested) {
			continue
		}
		if format != "" && format != ext {
			return nil, errors.New("архив содержит смешанные TS и MP4 части")
		}
		format = ext
		match := numberedSourceName.FindStringSubmatch(name)
		if match == nil {
			return nil, fmt.Errorf("неизвестное название части %q; ожидается часть 01%s, часть 02%s ...", name, ext, ext)
		}
		number, err := strconv.ParseUint(match[1], 10, 64)
		if err != nil || number == 0 {
			return nil, fmt.Errorf("неверный номер части %q", name)
		}
		path := filepath.Join(folder, name)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		minimum := int64(1)
		if ext == ".mp4" {
			minimum = 1024
		}
		if !info.Mode().IsRegular() || info.Size() < minimum {
			return nil, fmt.Errorf("часть %q пуста, неполна или является ссылкой", name)
		}
		parts = append(parts, numberedSource{number: number, path: path})
	}
	if len(parts) == 0 {
		return nil, errors.New("в каталоге нет пронумерованных TS или MP4 частей")
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].number < parts[j].number })
	result := make([]string, 0, len(parts))
	for i, part := range parts {
		if part.number != uint64(i)+1 {
			return nil, fmt.Errorf("ожидалась часть %d, найдена часть %d: имеются пропуски или повторяющиеся номера", i+1, part.number)
		}
		result = append(result, part.path)
	}
	return result, nil
}
