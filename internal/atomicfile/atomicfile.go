// Package atomicfile writes a durable replacement without ever removing the
// previous good version first. It is safe against process crashes while writing.
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

func Write(path string, content []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".jeyvo-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	defer temp.Close()
	if err = temp.Chmod(perm); err != nil {
		return err
	}
	if _, err = temp.Write(content); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = replace(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	_ = syncDirectory(dir) // Not supported by all operating systems/filesystems.
	return nil
}
