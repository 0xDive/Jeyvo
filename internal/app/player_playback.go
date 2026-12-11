package app

import (
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

type playbackCacheEntry struct {
	path     string
	bytes    int64
	modified time.Time
	value    mediaverify.Timeline
	valid    bool
}

type playbackInfoCache struct {
	sync.Mutex
	entries map[string]playbackCacheEntry
}

type playbackInfo struct {
	CapturedSeconds      float64 `json:"captured_seconds"`
	MetadataSeconds      float64 `json:"metadata_seconds,omitempty"`
	FormatSeconds        float64 `json:"format_seconds,omitempty"`
	VideoSeconds         float64 `json:"video_seconds,omitempty"`
	MetadataDisagreement bool    `json:"metadata_disagreement,omitempty"`
	MetadataAvailable    bool    `json:"metadata_available"`
	FileBytes            int64   `json:"file_bytes"`
}

// The independent metadata probe is intentionally separate from the browser's
// growing HTMLVideoElement.duration. This never modifies the original file or
// reports success of a full-frame verification.
func (a *API) recordingPlaybackInfo(w http.ResponseWriter, r *http.Request, id string) {
	var rec Record
	found := false
	for _, entry := range a.store.read().Recordings {
		if entry.ID == id {
			rec = entry
			found = true
			break
		}
	}
	if !found {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	path, err := a.recordingFile(id)
	if err != nil {
		httpapi.WriteError(w, 404, "Видео недоступно")
		return
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		httpapi.WriteError(w, 404, "Видео недоступно")
		return
	}
	info := playbackInfo{CapturedSeconds: rec.DurationSeconds, FileBytes: st.Size()}
	a.playbackCache.Lock()
	cached, ok := a.playbackCache.entries[id]
	if !ok || cached.path != path || cached.bytes != st.Size() || !cached.modified.Equal(st.ModTime()) {
		// Avoid holding the lock during the external FFprobe process.
		a.playbackCache.Unlock()
		timeline, probeErr := mediaverify.ProbeTimeline(r.Context(), path)
		a.playbackCache.Lock()
		if a.playbackCache.entries == nil {
			a.playbackCache.entries = map[string]playbackCacheEntry{}
		}
		if len(a.playbackCache.entries) > 48 {
			clear(a.playbackCache.entries)
		}
		cached = playbackCacheEntry{path: path, bytes: st.Size(), modified: st.ModTime(), value: timeline, valid: probeErr == nil}
		if r.Context().Err() == nil && cached.valid {
			a.playbackCache.entries[id] = cached
		}
	}
	a.playbackCache.Unlock()
	if cached.valid {
		info.MetadataAvailable = true
		info.MetadataSeconds = cached.value.DurationSeconds
		info.FormatSeconds = cached.value.FormatSeconds
		info.VideoSeconds = cached.value.VideoSeconds
		info.MetadataDisagreement = cached.value.Disagreement
	}
	// File size is deliberately read from the local registered file, not a
	// client-supplied URL. A request never starts transcoding or repairing.
	httpapi.WriteJSON(w, http.StatusOK, info)
}
