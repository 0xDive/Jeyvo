package app

import "testing"

func TestCPUUsageClampsBadSamples(t *testing.T) {
	if cpuUsage(1, 1.6, 2, 4) < 7.49 || cpuUsage(1, 1.6, 2, 4) > 7.51 {
		t.Fatalf("cpu calc: %v", cpuUsage(1, 1.6, 2, 4))
	}
	if cpuUsage(8, 7, 2, 4) != 0 || cpuUsage(1, 3, 0, 4) != 0 {
		t.Fatal("invalid cpu rate")
	}
}

// The UI must distinguish an unavailable disk probe from a real zero-byte disk.
func TestSystemMetricsReportDiskProbeStatusAndConfiguredPath(t *testing.T) {
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{store: store, runtimes: map[string]Runtime{}}
	stats := (&systemStats{}).Snapshot(m)
	if stats["disk_available"] != true {
		t.Fatalf("disk probe must be marked available, got %v", stats["disk_available"])
	}
	if stats["disk_path"] == "" {
		t.Fatal("disk path is not reported")
	}
	if stats["cpu_sampled"] != false {
		t.Fatalf("first CPU reading must not be shown as a measured zero, got %v", stats["cpu_sampled"])
	}
}
