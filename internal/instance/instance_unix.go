//go:build !windows

package instance

import (
	"os"
	"syscall"
)

type nativeLock struct{}

func lockFile(f *os.File) (nativeLock, error) {
	return nativeLock{}, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
func unlockFile(f *os.File, _ nativeLock) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
