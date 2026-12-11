package platform

import (
	"context"
	"os/exec"
)

// CommandContext runs non-interactive external helpers, such as
// FFmpeg and FFprobe. On Windows these must never create a console window,
// even when the parent application is built with -H windowsgui.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	HideCommandWindow(cmd)
	// Killing only the Jeyvo media child can leave its FFmpeg encoder in
	// the background. Terminate the whole process tree on cancellation.
	cmd.Cancel = func() error { return TerminateCommandTree(cmd) }
	return cmd
}
