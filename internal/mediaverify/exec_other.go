//go:build !windows

package mediaverify

import "os/exec"

func hideCommandWindow(_ *exec.Cmd) {}
