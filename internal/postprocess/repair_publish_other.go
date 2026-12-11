//go:build !windows

package postprocess

import "errors"

// PublishRepairRename attempts to publish an encoded file without replacing
// an already completed recording. The hard-link path is preferred.
func PublishRepairRename(temp, dest string) error {
	return errors.New("файловая система не поддерживает создание исправленного MP4 без перезаписи")
}
