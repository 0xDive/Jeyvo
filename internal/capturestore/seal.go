package capturestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Seal closes the handoff from capture to postprocessing. Only a generated
// source belonging to the given recording/index, with an authenticated V2
// checkpoint, can become a final media part. Uncommitted bytes are discarded
// by RepairTempFile only after the committed prefix has passed validation.
func Seal(stem string, index int, part Part) (Part, error) {
	if !strings.HasSuffix(part.Path, ".part") {
		return part, nil
	}
	ext := SourceExtension(part.Path)
	if !filepath.IsAbs(stem) || ext == "" || index < 1 || index > 9999 ||
		filepath.Clean(part.Path) != filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d%s.part", index, ext)) {
		return part, errors.New("незавершённая часть не принадлежит проверяемой записи")
	}
	cp, err := Load(part.Path)
	if err != nil {
		return part, fmt.Errorf("контрольная точка части %d: %w", index, err)
	}
	if cp.Version != 2 || cp.LastSegmentBytes <= 0 || (ext == ".mp4" && cp.InitBytes == 0) {
		return part, fmt.Errorf("часть %d: отсутствует надёжная контрольная точка V2", index)
	}
	sealed, err := RepairTempFile(part.Path)
	if err != nil {
		return part, fmt.Errorf("не удалось подтвердить часть %d: %w", index, err)
	}
	st, err := os.Lstat(sealed)
	if err != nil || !st.Mode().IsRegular() || st.Size() != cp.Bytes {
		return part, fmt.Errorf("часть %d изменилась при закрытии", index)
	}
	part.Path, part.Bytes, part.Duration = sealed, cp.Bytes, cp.Duration
	return part, nil
}
