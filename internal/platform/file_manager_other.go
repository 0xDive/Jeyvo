//go:build !windows

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func CanOpenHostFileManager() bool {
	if runtime.GOOS == "darwin" {
		// SSH-only sessions normally have no access to a visible Mac desktop.
		return os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == ""
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

func OpenHostFileManager(folder string) error {
	if !CanOpenHostFileManager() {
		return fmt.Errorf("no graphical session available")
	}
	executable := "xdg-open"
	if runtime.GOOS == "darwin" {
		executable = "open"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, folder)
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Avoid logging or exposing arbitrary command output or local paths.
		if ctx.Err() != nil {
			return fmt.Errorf("file manager timed out: %w", ctx.Err())
		}
		return fmt.Errorf("file manager command failed: %w (%s)", err, strings.TrimSpace(string(output[:min(len(output), 160)])))
	}
	return nil
}
