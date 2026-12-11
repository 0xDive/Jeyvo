//go:build windows

package atomicfile

import (
	"os"
	"syscall"
	"unsafe"
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

const moveFileReplaceExisting = 0x1
const moveFileWriteThrough = 0x8

func replace(source, target string) error {
	src, err := syscall.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	dst, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	success, _, err := moveFileExW.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), moveFileReplaceExisting|moveFileWriteThrough)
	if success != 0 {
		return nil
	}
	if err != nil && err != syscall.Errno(0) {
		return err
	}
	return os.ErrInvalid
}
func syncDirectory(_ string) error { return nil }
