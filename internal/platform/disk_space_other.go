//go:build !linux && !darwin && !windows

package platform

import "errors"

func AvailableDiskSpace(_ string) (uint64, error) {
	return 0, errors.New("free disk space detection is unsupported")
}
