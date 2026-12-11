//go:build windows

package postprocess

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Windows supports atomic rename without replacement via MoveFileExW. Unlike
// hard links, this also works with exFAT-formatted recording drives.
// PublishRepairRename attempts to publish an encoded file without replacing
// an already completed recording. The hard-link path is preferred.
func PublishRepairRename(temp, dest string) error {
	from, err := syscall.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")
	const moveFileWriteThrough = uintptr(0x8)
	ok, _, cause := proc.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), moveFileWriteThrough)
	if ok != 0 {
		return nil
	}
	return fmt.Errorf("Windows не сохранил исправленный MP4 без замены оригинала: %w", cause)
}
