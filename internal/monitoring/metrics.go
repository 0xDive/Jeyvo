package monitoring

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const monitorMetricMax = 8640 // 24 hours sampled every 10 seconds
const monitorMetricRotateBytes = 4 << 20

type MonitorPoint struct {
	At                time.Time `json:"at"`
	CPUPercent        float64   `json:"cpu_percent"`
	CPUSampled        bool      `json:"cpu_sampled"`
	HeapBytes         uint64    `json:"heap_bytes"`
	Goroutines        int       `json:"goroutines"`
	DiskFreeBytes     uint64    `json:"disk_free_bytes"`
	DiskAvailable     bool      `json:"disk_available"`
	RecordingBps      float64   `json:"recording_bps"`
	RecordingChannels int       `json:"recording_channels"`
	JobsFailed        int       `json:"jobs_failed"`
}

type MonitorHistory struct {
	WindowStart     time.Time      `json:"window_start"`
	WindowEnd       time.Time      `json:"window_end"`
	Points          []MonitorPoint `json:"points"`
	IntervalSeconds int            `json:"interval_seconds"`
	RetentionHours  int            `json:"retention_hours"`
}

type MetricHistory struct {
	mu     sync.RWMutex
	path   string
	points []MonitorPoint
}

func NewMetricHistory(dataDir string) *MetricHistory {
	h := &MetricHistory{path: filepath.Join(dataDir, "diagnostics", "metrics.jsonl")}
	now := time.Now()
	for i := 1; i >= 0; i-- {
		p := h.path
		if i != 0 {
			p += fmt.Sprintf(".%d", i)
		}
		file, err := os.Open(p)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 1024), 64*1024)
		for scanner.Scan() {
			var point MonitorPoint
			if json.Unmarshal(scanner.Bytes(), &point) == nil && !point.At.IsZero() && point.At.After(now.Add(-24*time.Hour)) && !point.At.After(now.Add(time.Minute)) {
				// Keep order and do not reload duplicates from a previous run.
				if len(h.points) == 0 || point.At.After(h.points[len(h.points)-1].At) {
					h.points = append(h.points, point)
				}
			}
		}
		_ = file.Close()
	}
	if len(h.points) > monitorMetricMax {
		h.points = h.points[len(h.points)-monitorMetricMax:]
	}
	return h
}

func PointFromSnapshot(stats map[string]any) MonitorPoint {
	p := MonitorPoint{At: time.Now().UTC()}
	if v, ok := stats["time"].(time.Time); ok {
		p.At = v
	}
	p.CPUPercent, _ = stats["cpu_percent"].(float64)
	p.CPUSampled, _ = stats["cpu_sampled"].(bool)
	p.HeapBytes, _ = stats["memory_heap_bytes"].(uint64)
	p.Goroutines, _ = stats["goroutines"].(int)
	p.DiskFreeBytes, _ = stats["disk_free_bytes"].(uint64)
	p.DiskAvailable, _ = stats["disk_available"].(bool)
	p.RecordingBps, _ = stats["recording_bps"].(float64)
	p.RecordingChannels, _ = stats["recording_channels"].(int)
	if jobs, ok := stats["jobs"].(map[string]int); ok {
		p.JobsFailed = jobs["failed"]
	}
	return p
}

func (h *MetricHistory) Add(point MonitorPoint) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if point.At.IsZero() {
		point.At = time.Now().UTC()
	}
	h.points = append(h.points, point)
	cutoff := point.At.Add(-24 * time.Hour)
	from := 0
	for from < len(h.points) && h.points[from].At.Before(cutoff) {
		from++
	}
	if from > 0 {
		h.points = append([]MonitorPoint(nil), h.points[from:]...)
	}
	if len(h.points) > monitorMetricMax {
		h.points = append([]MonitorPoint(nil), h.points[len(h.points)-monitorMetricMax:]...)
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(point)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if st, e := os.Stat(h.path); e == nil && st.Size()+int64(len(b)) > monitorMetricRotateBytes {
		if err := rotateMonitorFile(h.path, 1); err != nil {
			return err
		}
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	ce := f.Close()
	if err != nil {
		return err
	}
	return ce
}

func (h *MetricHistory) History(since time.Time, max int) MonitorHistory {
	ret := MonitorHistory{WindowStart: since.UTC(), WindowEnd: time.Now().UTC(), Points: []MonitorPoint{}, IntervalSeconds: 10, RetentionHours: 24}
	if h == nil {
		return ret
	}
	if max <= 0 || max > 720 {
		max = 720
	}
	if max == 1 {
		h.mu.RLock()
		defer h.mu.RUnlock()
		if len(h.points) > 0 && !h.points[len(h.points)-1].At.Before(since) {
			ret.Points = append(ret.Points, h.points[len(h.points)-1])
		}
		return ret
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	first := 0
	for first < len(h.points) && h.points[first].At.Before(since) {
		first++
	}
	data := h.points[first:]
	if len(data) <= max {
		ret.Points = append(ret.Points, data...)
		return ret
	}
	// Downsample for dense time windows while retaining the newest point.
	step := (len(data)-1)/(max-1) + 1
	for i := 0; i < len(data); i += step {
		ret.Points = append(ret.Points, data[i])
	}
	if len(ret.Points) == 0 || !ret.Points[len(ret.Points)-1].At.Equal(data[len(data)-1].At) {
		if len(ret.Points) >= max {
			ret.Points = ret.Points[:max-1]
		}
		ret.Points = append(ret.Points, data[len(data)-1])
	}
	return ret
}
