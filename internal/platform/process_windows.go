//go:build windows

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const CreateNoWindow = 0x08000000 // Win32 CREATE_NO_WINDOW

func HideCommandWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: CreateNoWindow,
	}
}

func TerminateCommandTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	// On Windows os.Process.Kill only stops the wrapper. taskkill /T /F also
	// terminates FFmpeg children of the Jeyvo media subcommand.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	killer := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	HideCommandWindow(killer)
	if err := killer.Run(); err == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && err != os.ErrProcessDone {
		return fmt.Errorf("остановка дерева процессов: %w", err)
	}
	return nil
}
