//go:build windows

package platform

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var diskFreeSpaceExW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func AvailableDiskSpace(root string) (uint64, error) {
	full, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	drive := filepath.VolumeName(full)
	if drive == "" {
		drive = full
	}
	drive += `\`
	p, err := syscall.UTF16PtrFromString(drive)
	if err != nil {
		return 0, err
	}
	var available uint64
	ok, _, e := diskFreeSpaceExW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&available)), 0, 0)
	if ok != 0 {
		return available, nil
	}
	if e != nil && e != syscall.Errno(0) {
		return 0, e
	}
	return 0, os.ErrInvalid
}
