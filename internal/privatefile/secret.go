// Package privatefile stores application credentials outside the public state.
// On Windows, data is encrypted using per-user DPAPI; on other platforms the
// data is stored in mode 0600 and should be protected by the user's account.
package privatefile

import (
	"bytes"
	"errors"
	"os"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

var header = []byte("JEYVO_DPAPI_V1\n")

func Write(path string, plain []byte) error {
	if len(plain) == 0 {
		return atomicfile.Write(path, []byte{}, 0600)
	}
	encrypted, err := protect(plain)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, encrypted, 0600)
}
func Read(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(raw, header) {
		return unprotect(raw)
	}
	// Older releases used plaintext. The caller re-saves after reading.
	if len(raw) > 1024*1024 {
		return nil, errors.New("credential file unexpectedly large")
	}
	// Windows versions before v4 stored credentials in plaintext. Seal
	// those bytes immediately, before the application starts background
	// workers; future launches read only protected credentials.
	if len(raw) != 0 && needsLegacyMigration() {
		if err := Write(path, raw); err != nil {
			return nil, err
		}
	}
	return raw, nil
}
