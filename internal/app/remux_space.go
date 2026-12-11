package app

import (
	"fmt"
	"os"
	"path/filepath"
)

// ensureRemuxFreeSpace checks the output volume before an optional second
// FFmpeg pass. The native remuxer may already have allocated and quarantined a
// large output; another full-sized copy must not exhaust recording storage.
func ensureRemuxFreeSpace(parts []string, target string, minFreeGB int) error {
	var bytesRequired uint64
	for _, part := range parts {
		st, err := os.Stat(part)
		if err != nil {
			return fmt.Errorf("исходная часть недоступна: %w", err)
		}
		if st.Size() < 0 {
			return fmt.Errorf("некорректный размер части %s", filepath.Base(part))
		}
		required := uint64(st.Size())
		if bytesRequired > ^uint64(0)-required {
			return fmt.Errorf("слишком большой размер исходных частей")
		}
		bytesRequired += required
	}
	free, err := availableDiskSpace(filepath.Dir(target))
	if err != nil {
		return fmt.Errorf("не удалось проверить свободное место: %w", err)
	}
	reserve := uint64(maxInt(0, minFreeGB)) << 30
	if bytesRequired > ^uint64(0)-reserve || bytesRequired+reserve > free {
		return fmt.Errorf("недостаточно свободного места для резервного объединения без перекодирования: доступно %.1f ГиБ, исходные части %.1f ГиБ, резерв %d ГиБ", float64(free)/(1<<30), float64(bytesRequired)/(1<<30), minFreeGB)
	}
	return nil
}
