package app

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

type systemStats struct {
	mu         sync.Mutex
	cpuSeconds float64
	cpuWhen    time.Time
}

func cpuUsage(before, after, elapsed float64, cores int) float64 {
	if elapsed <= 0 || cores <= 0 || after < before {
		return 0
	}
	pct := (after - before) / elapsed * 100 / float64(cores)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}
func (s *systemStats) Snapshot(m *Manager) map[string]any {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	cpu, err := processCPUSeconds()
	now := time.Now()
	s.mu.Lock()
	usage := 0.0
	sampled := err == nil && !s.cpuWhen.IsZero()
	if sampled {
		usage = cpuUsage(s.cpuSeconds, cpu, now.Sub(s.cpuWhen).Seconds(), runtime.NumCPU())
	}
	if err == nil {
		s.cpuSeconds = cpu
		s.cpuWhen = now
	}
	s.mu.Unlock()
	records := m.store.read()
	statuses := m.statuses()
	totalRate := float64(0)
	recording := 0
	for _, state := range statuses {
		if state.State == "recording" || state.State == "ads" {
			recording++
			totalRate += state.SpeedBps
		}
	}
	counts := map[string]int{"pending": 0, "running": 0, "failed": 0, "cancelled": 0, "cancelling": 0}
	if m.queue != nil {
		recordMap := make(map[string]Record, len(records.Recordings))
		for _, rec := range records.Recordings {
			recordMap[rec.ID] = rec
		}
		for _, j := range m.queue.List() {
			if !jobs.IsMedia(j.Kind) && j.Kind != jobs.Verify {
				continue
			}
			if stoppedProcessingJob(j) {
				counts["cancelled"]++
			} else if openProcessingFailure(j, recordMap) {
				counts["failed"]++
			} else if j.State != jobs.Failed {
				counts[string(j.State)]++
			}
		}
	}
	var diskFree uint64
	free, diskErr := availableDiskSpace(records.Settings.RecordingsDir)
	if diskErr == nil {
		diskFree = free
	}
	return map[string]any{
		"cpu_percent": usage, "cpu_sampled": sampled,
		"memory_heap_bytes": mem.Alloc, "goroutines": runtime.NumGoroutine(), "num_cpu": runtime.NumCPU(),
		"disk_reserve_bytes": uint64(max(0, records.Settings.MinFreeGB)) << 30,
		"disk_free_bytes":    diskFree, "disk_available": diskErr == nil, "disk_path": records.Settings.RecordingsDir,
		"recording_bps": totalRate, "recording_channels": recording, "jobs": counts, "time": now.UTC(),
	}
}

// Explicit opt-in only: nvidia-smi must not pop up on every dashboard refresh.
func queryGPU(ctx context.Context) map[string]any {
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return map[string]any{"available": false, "reason": "nvidia-smi не найден; Apple GPU проверяется через VideoToolbox"}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	data, err := backgroundCommandContext(ctx, path, "--query-gpu=name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return map[string]any{"available": false, "reason": "nvidia-smi не смог получить сведения о GPU"}
	}
	var devices []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Split(line, ",")
		if len(fields) != 4 {
			continue
		}
		util, _ := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64)
		used, _ := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		total, _ := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64)
		devices = append(devices, map[string]any{"name": strings.TrimSpace(fields[0]), "percent": util, "memory_used_mb": used, "memory_total_mb": total})
	}
	return map[string]any{"available": len(devices) > 0, "devices": devices}
}
