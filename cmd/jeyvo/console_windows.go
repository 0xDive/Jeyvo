//go:build windows

package main

import (
	"log"
	"os"
	"syscall"
)

const attachParentConsole = ^uintptr(0) // ATTACH_PARENT_PROCESS

var (
	cliKernel32      = syscall.NewLazyDLL("kernel32.dll")
	cliAttachConsole = cliKernel32.NewProc("AttachConsole")
	cliAllocConsole  = cliKernel32.NewProc("AllocConsole")
	cliSetStdHandle  = cliKernel32.NewProc("SetStdHandle")
)

// A Windows GUI-subsystem executable has no console by default. Preserve
// inherited pipes when run as a background job, otherwise attach to the shell's
// console. An explicit --console can allocate one when launched via Explorer.
// Note: cmd.exe does not synchronously wait for GUI programs invoked directly;
// use `start /wait` (see scripts/jeyvo-cli.cmd) for exit status.
func prepareCLIOutput(allocate bool) {
	stdoutValid := fileUsable(os.Stdout)
	stderrValid := fileUsable(os.Stderr)
	if stdoutValid && stderrValid {
		return
	}
	attached, _, _ := cliAttachConsole.Call(attachParentConsole)
	if attached == 0 && allocate {
		_, _, _ = cliAllocConsole.Call()
	}
	if !stdoutValid {
		if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = out
			cliSetStdHandle.Call(^uintptr(10), out.Fd()) // STD_OUTPUT_HANDLE=-11
		}
	}
	if !stderrValid {
		if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stderr = out
			cliSetStdHandle.Call(^uintptr(11), out.Fd()) // STD_ERROR_HANDLE=-12
		}
	}
	log.SetOutput(os.Stderr)
}

func fileUsable(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := f.Stat()
	return err == nil
}
