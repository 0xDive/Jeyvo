//go:build windows

package platform

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	folderKernel32     = syscall.NewLazyDLL("kernel32.dll")
	folderGetSession   = folderKernel32.NewProc("ProcessIdToSessionId")
	folderShell32      = syscall.NewLazyDLL("shell32.dll")
	folderShellExecute = folderShell32.NewProc("ShellExecuteW")
)

// Windows services normally run in session 0, where Explorer cannot show an
// interactive window. Do not return a spurious success from that session.
func CanOpenHostFileManager() bool {
	var session uint32
	ok, _, _ := folderGetSession.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&session)))
	return ok != 0 && session != 0
}

// ShellExecute uses the interactive shell, not the hidden-console process
// runner reserved for FFmpeg. A successful call means only that the shell
// accepted the request; it cannot prove that the Explorer window is visible.
func OpenHostFileManager(folder string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	path, err := syscall.UTF16PtrFromString(folder)
	if err != nil {
		return err
	}
	code, _, lastErr := folderShellExecute.Call(
		0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(path)), 0, 0, 1,
	)
	if code <= 32 {
		return fmt.Errorf("ShellExecuteW rejected folder open (code %d): %v", code, lastErr)
	}
	return nil
}
