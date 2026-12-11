//go:build windows

package updater

import (
	"errors"
	"os/exec"
	"strings"
)

func Launch(packageFile, method, _ string) (bool, error) {
	if method != "windows-installer" || !strings.HasSuffix(strings.ToLower(packageFile), "-setup.exe") {
		return false, errors.New("портативная версия обновляется вручную")
	}
	// Inno Setup closes the existing executable and reinstalls into the same
	// per-user directory. Its silent [Run] entry starts the new Jeyvo process.
	cmd := exec.Command(packageFile, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/CLOSEAPPLICATIONS", "/MERGETASKS=restartafterupdate")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return false, err
	}
	if err := cmd.Process.Release(); err != nil {
		return false, err
	}
	return true, nil
}
