package app

import (
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// Peaks represent measured chat traffic, never speculative audience counts.
type streamMoment struct {
	At    float64 `json:"at_seconds"`
	End   float64 `json:"end_seconds"`
	Count int     `json:"messages"`
	Label string  `json:"label"`
	Level string  `json:"level"`
}

func chatMoments(activity []ChatActivityPoint, bucket int) []streamMoment {
	if bucket <= 0 || bucket > 3600 || len(activity) == 0 {
		return []streamMoment{}
	}
	counts := make([]int, len(activity))
	for i, p := range activity {
		counts[i] = p.Messages
	}
	sorted := append([]int(nil), counts...)
	sort.Ints(sorted)
	median := float64(sorted[len(sorted)/2])
	base := math.Max(8, median)
	result := make([]streamMoment, 0, 24)
	for i, p := range activity {
		if p.Messages < 15 || float64(p.Messages) < base*2.2 {
			continue
		}
		left, right := 0, 0
		if i > 0 && activity[i-1].AtSeconds == p.AtSeconds-bucket {
			left = activity[i-1].Messages
		}
		if i+1 < len(activity) && activity[i+1].AtSeconds == p.AtSeconds+bucket {
			right = activity[i+1].Messages
		}
		if p.Messages < left || p.Messages < right {
			continue
		}
		// Peak time is at middle of a known bucket; user can adjust clip boundaries.
		at := float64(p.AtSeconds) + float64(bucket)/2
		result = append(result, streamMoment{At: at, End: float64(p.AtSeconds + bucket), Count: p.Messages, Label: fmt.Sprintf("Пик чата · %d сообщений", p.Messages), Level: "activity"})
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Count > result[j].Count })
	if len(result) > 20 {
		result = result[:20]
	}
	sort.Slice(result, func(i, j int) bool { return result[i].At < result[j].At })
	return result
}

func (a *API) handleMoments(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/moments/") {
		return false
	}
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/moments/")
	if !validSearchID(id) {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	rec, ok := findRecordByID(a.store.read().Recordings, id)
	if !ok {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	summary, err := recordChatSummary(rec)
	if err != nil {
		httpapi.WriteError(w, 409, err.Error())
		return true
	}
	peaks := chatMoments(summary.Activity, summary.BucketSeconds)
	httpapi.WriteJSON(w, 200, map[string]any{"record_id": id, "moments": peaks, "total_messages": summary.TotalMessages, "bucket_seconds": summary.BucketSeconds, "computed_at": time.Now().UTC(), "method": "Наблюдаемые всплески сообщений, не AI-распознавание событий"})
	return true
}

// Expose high-level disk pressure without projecting unknown future capture bitrates.
func (a *API) handleStorageForecast(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/storage/dvr-cache/prune" {
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil || len(body) != 0 {
			httpapi.WriteError(w, 400, "Передайте пустой объект")
			return true
		}
		dir := filepath.Join(filepath.Dir(a.store.file), "dvr-cache")
		removed := a.dvrCache.pruneNow(dir, time.Now().Add(-2*time.Hour))
		files, size := dvrCacheSize(dir)
		httpapi.WriteJSON(w, 200, map[string]any{"removed_files": removed, "remaining_files": files, "remaining_bytes": size, "note": "Только осиротевшие временные MP4 старше двух часов; исходные видео не затрагиваются"})
		return true
	}
	if r.URL.Path != "/api/storage/forecast" {
		return false
	}
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	s := a.store.read()
	now := time.Now()
	bytes := int64(0)
	seconds := float64(0)
	samples := 0
	for _, rec := range s.Recordings {
		if rec.StartedAt.Before(now.Add(-14*24*time.Hour)) || rec.StartedAt.After(now) || rec.DurationSeconds < 300 || rec.Bytes < 1024*1024 {
			continue
		}
		if rec.Status != "done" && rec.Status != "stopped" && rec.Status != "recording" {
			continue
		}
		bytes += rec.Bytes
		seconds += rec.DurationSeconds
		samples++
	}
	avg := float64(0)
	if seconds > 0 {
		avg = float64(bytes) / seconds
	}
	free, freeErr := availableDiskSpace(s.Settings.RecordingsDir)
	freeOK := freeErr == nil
	hours := float64(0)
	if freeOK && avg > 0 {
		hours = float64(free) / avg / 3600
	}
	cacheFiles, cacheBytes := dvrCacheSize(filepath.Join(filepath.Dir(a.store.file), "dvr-cache"))
	httpapi.WriteJSON(w, 200, map[string]any{"recent_recordings": samples, "sample_seconds": seconds, "average_bytes_per_second": avg, "free_bytes": free, "free_available": freeOK, "continuous_capture_hours": hours, "dvr_cache_bytes": cacheBytes, "dvr_cache_files": cacheFiles, "model": "По реальным байтам за последние 14 дней; прогноз только при непрерывной записи с исторической средней скоростью. DVR-кэш расположен в каталоге данных приложения."})
	return true
}
