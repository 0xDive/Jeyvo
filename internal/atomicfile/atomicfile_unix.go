//go:build !windows

package atomicfile

import (
	"os"
)

func replace(source, target string) error { return os.Rename(source, target) }
func syncDirectory(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
