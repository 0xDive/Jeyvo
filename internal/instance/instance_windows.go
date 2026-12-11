//go:build windows

package instance

import (
	"os"
	"syscall"
	"unsafe"
)

type nativeLock struct{ overlapped syscall.Overlapped }

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var lockFileEx = kernel32.NewProc("LockFileEx")
var unlockFileEx = kernel32.NewProc("UnlockFileEx")

func lockFile(f *os.File) (nativeLock, error) {
	var n nativeLock
	ok, _, err := lockFileEx.Call(f.Fd(), 0x2|0x1, 0, 1, 0, uintptr(unsafe.Pointer(&n.overlapped)))
	if ok == 0 {
		return n, err
	}
	return n, nil
}
func unlockFile(f *os.File, n nativeLock) error {
	ok, _, err := unlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&n.overlapped)))
	if ok == 0 {
		return err
	}
	return nil
}
