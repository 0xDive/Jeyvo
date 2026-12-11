//go:build windows

package platform

import "syscall"

func ProcessCPUSeconds() (float64, error) {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, err
	}
	var start, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &start, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return float64((uint64(kernel.HighDateTime)<<32|uint64(kernel.LowDateTime))+(uint64(user.HighDateTime)<<32|uint64(user.LowDateTime))) / 1e7, nil
}
