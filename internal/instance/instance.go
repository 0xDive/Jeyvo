// Package instance prevents concurrent Jeyvo servers from modifying the
// same durable history/queue. OS file locks are released even after a crash.
package instance

import (
	"os"
	"path/filepath"
)

type Lock struct {
	file     *os.File
	platform nativeLock
}

func Acquire(dataDir string) (*Lock, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dataDir, ".jeyvo.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	native, err := lockFile(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	return &Lock{file: file, platform: native}, nil
}
func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := unlockFile(l.file, l.platform)
	e := l.file.Close()
	l.file = nil
	if err != nil {
		return err
	}
	return e
}
