//go:build windows

package app

// Windows uses the same GUI-subsystem executable for tray and CLI modes.
func defaultTray() bool { return true }
