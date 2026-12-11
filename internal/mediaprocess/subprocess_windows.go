//go:build windows

package mediaprocess

import (
	"os/exec"
	"syscall"
)

// The unified Jeyvo.exe uses the Windows GUI subsystem. The media
// subcommand must not flash a console window for every FFmpeg/FFprobe child.
func hideMediaCommandWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
