//go:build !windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func HideCommandWindow(cmd *exec.Cmd) {
	// Create a dedicated process group so a cancelled media helper cannot
	// leave FFmpeg/FFprobe children running on Linux and macOS.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func TerminateCommandTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	// The group can disappear between ctx.Done and Cancel.
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return cmd.Process.Kill()
}
