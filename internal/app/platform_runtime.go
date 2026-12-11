package app

import (
	"context"
	"os/exec"

	hostplatform "github.com/0xDive/jeyvo/internal/platform"
)

// These adapters preserve the service-facing functions while platform details
// live in their own package with platform-specific build tags.
var errDiskLow = hostplatform.ErrDiskLow

type diskSpaceFunc = hostplatform.DiskSpaceFunc

func availableDiskSpace(path string) (uint64, error) { return hostplatform.AvailableDiskSpace(path) }
func requireDiskSpace(path string, minimumGiB int, space diskSpaceFunc) error {
	return hostplatform.RequireDiskSpace(path, minimumGiB, space)
}
func processCPUSeconds() (float64, error) { return hostplatform.ProcessCPUSeconds() }
func backgroundCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return hostplatform.CommandContext(ctx, name, args...)
}
func hideCommandWindow(cmd *exec.Cmd)       { hostplatform.HideCommandWindow(cmd) }
func canOpenHostFileManager() bool          { return hostplatform.CanOpenHostFileManager() }
func openHostFileManager(path string) error { return hostplatform.OpenHostFileManager(path) }
