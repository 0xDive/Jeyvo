//go:build !windows

package app

import (
	"context"
	"errors"
)

// The Windows GUI binary implements its tray natively in Go. macOS uses the
// bundled Cocoa menu-bar app; Linux uses a user service + desktop tray helper.
func runTray(_ context.CancelFunc, _, _ string) error {
	return errors.New("встроенный --tray доступен в Windows. macOS: scripts/build_macos_app.sh; Linux: scripts/install_linux_desktop.sh")
}
