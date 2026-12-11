//go:build darwin

package updater

import (
	"errors"
	"os/exec"
	"strings"
)

func Launch(packageFile, method, _ string) (bool, error) {
	if method != "macos-installer" || !strings.HasSuffix(packageFile, ".pkg") {
		return false, errors.New("Portable .app: распакуйте ZIP и выполните install.sh после закрытия Jeyvo")
	}
	// Unsigned / unnotarized PKG cannot silently bypass macOS authorization.
	// Opening the native installer requires the user's explicit OS approval.
	if err := exec.Command("open", packageFile).Start(); err != nil {
		return false, err
	}
	return false, nil
}
