package app

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiskSpaceThresholdCanBeEnforcedAndDisabled(t *testing.T) {
	probe := func(string) (uint64, error) { return 512 << 20, nil }
	if err := requireDiskSpace("some/path", 2, probe); !errors.Is(err, errDiskLow) {
		t.Fatalf("low disk not detected: %v", err)
	}
	if err := requireDiskSpace("some/path", 0, probe); err != nil {
		t.Fatalf("disabled threshold blocked recording: %v", err)
	}
	probe = func(string) (uint64, error) { return 10 << 30, nil }
	if err := requireDiskSpace("some/path", 2, probe); err != nil {
		t.Fatal(err)
	}
}

func TestDiskSpaceErrorsDoNotPretendThereIsEnoughSpace(t *testing.T) {
	failure := errors.New("volume unavailable")
	err := requireDiskSpace("some/path", 2, func(string) (uint64, error) { return 0, failure })
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "volume unavailable") {
		t.Fatalf("disk check ignored failure: %v", err)
	}
}

// A newly installed Jeyvo points to a folder that does not exist yet.
// Displaying 0 bytes free in the dashboard in this case is misleading.
func TestDiskProbeForNewRecordingsFolder(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("unsupported platform")
	}
	path := filepath.Join(t.TempDir(), "future", "recordings")
	free, err := availableDiskSpace(path)
	if err != nil || free == 0 {
		t.Fatalf("fresh recordings directory should use its existing volume: bytes=%d err=%v", free, err)
	}
}
