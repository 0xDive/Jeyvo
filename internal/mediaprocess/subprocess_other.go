//go:build !windows

package mediaprocess

import "os/exec"

func hideMediaCommandWindow(_ *exec.Cmd) {}
