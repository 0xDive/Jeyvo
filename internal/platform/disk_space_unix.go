//go:build linux || darwin

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Statfs requires an existing path. At first launch the configured recording
// folder normally doesn't exist yet; probe the nearest existing parent.
// Recording still creates and checks its actual target before writing.
func AvailableDiskSpace(root string) (uint64, error) {
	if root == "" {
		return 0, errors.New("папка записей не указана")
	}
	path, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	for {
		info, e := os.Stat(path)
		if e == nil && info.IsDir() {
			break
		}
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return 0, e
		}
		parent := filepath.Dir(path)
		if parent == path {
			return 0, os.ErrNotExist
		}
		path = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
