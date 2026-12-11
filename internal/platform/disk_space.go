package platform

import (
	"errors"
	"fmt"
)

var ErrDiskLow = errors.New("на диске заканчивается свободное место")

type DiskSpaceFunc func(string) (uint64, error)

func RequireDiskSpace(root string, minFreeGiB int, space DiskSpaceFunc) error {
	if minFreeGiB <= 0 {
		return nil
	}
	available, err := space(root)
	if err != nil {
		return fmt.Errorf("проверка свободного места: %w", err)
	}
	if available < uint64(minFreeGiB)<<30 {
		return fmt.Errorf("%w: осталось %.2f ГиБ, требуется минимум %d ГиБ", ErrDiskLow, float64(available)/float64(uint64(1)<<30), minFreeGiB)
	}
	return nil
}
