//go:build !linux && !darwin && !windows

package platform

import "errors"

func ProcessCPUSeconds() (float64, error) { return 0, errors.New("unsupported") }
