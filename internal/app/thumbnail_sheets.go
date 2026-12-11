package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// Thumbnail sheets avoid a new FFmpeg invocation every time the cursor moves.
// One compact sheet contains at most 120 keyframe previews. Generation is
// asynchronous, bounded, and tied to the current local media fingerprint.
const (
	thumbnailSheetColumns     = 10
	thumbnailSheetRows        = 12
	thumbnailSheetFrameWidth  = 192
	thumbnailSheetFrameHeight = 108
)

var thumbnailSheetSlots = make(chan struct{}, 1)

type thumbnailSheetSource struct {
	id, media, path, fingerprint string
	size                         int64
	modified                     time.Time
	duration                     float64
	step                         int64
	count                        int
}

func thumbnailSheetDuration(rec Record) float64 {
	// The playable MP4 length must take precedence over the capture clock (a
	// recording can be repaired into a shorter file).
	if rec.Verification.DurationSeconds > 0 {
		return rec.Verification.DurationSeconds
	}
	if len(rec.Files) == 1 && rec.Files[0].Duration > 0 {
		return rec.Files[0].Duration
	}
	return rec.DurationSeconds
}

func (a *API) thumbnailSheetSource(id string) (thumbnailSheetSource, error) {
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
		return thumbnailSheetSource{}, fmt.Errorf("запись не найдена")
	}
	media, err := a.recordingFile(id)
	if err != nil {
		return thumbnailSheetSource{}, err
	}
	info, err := os.Lstat(media)
	if err != nil || !info.Mode().IsRegular() {
		return thumbnailSheetSource{}, fmt.Errorf("видеофайл недоступен")
	}
	duration := thumbnailSheetDuration(rec)
	step := timelineThumbnailStep(duration)
	if step == 0 || duration > 7*24*3600 {
		return thumbnailSheetSource{}, fmt.Errorf("недоступная длительность")
	}
	count := int(math.Ceil(duration / float64(step)))
	if count < 1 || count > thumbnailMaxSlots {
		return thumbnailSheetSource{}, fmt.Errorf("некорректная длина шкалы")
	}
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", id, media, info.Size(), info.ModTime().UnixNano())))
	idHash := sha256.Sum256([]byte(id))
	cacheDir := filepath.Join(filepath.Dir(a.store.file), "thumbnails", hex.EncodeToString(idHash[:]))
	fingerprintText := hex.EncodeToString(fingerprint[:])
	return thumbnailSheetSource{
		id: id, media: media, path: filepath.Join(cacheDir, fingerprintText+"-sheet.jpg"), fingerprint: fingerprintText,
		size: info.Size(), modified: info.ModTime(), duration: duration, step: step, count: count,
	}, nil
}

func validThumbnailSheet(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 64 || info.Size() > 8<<20 {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	prefix := make([]byte, 3)
	if n, _ := file.Read(prefix); n != 3 {
		return false
	}
	return prefix[0] == 0xff && prefix[1] == 0xd8 && prefix[2] == 0xff
}

func (a *API) recordingThumbnailSheet(w http.ResponseWriter, r *http.Request, id string, image bool) {
	if r.Method != http.MethodGet && !(image && r.Method == http.MethodHead) {
		httpapi.WriteError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	source, err := a.thumbnailSheetSource(id)
	if err != nil {
		httpapi.WriteError(w, http.StatusNotFound, "Превью недоступно: "+err.Error())
		return
	}
	if image {
		if !validThumbnailSheet(source.path) {
			httpapi.WriteError(w, http.StatusNotFound, "Превью ещё готовится")
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeFile(w, r, source.path)
		return
	}
	imageURL := "/api/recordings/" + id + "/thumbnail-sheet.jpg?rev=" + source.fingerprint[:16]
	response := map[string]any{
		"step_seconds": source.step, "count": source.count,
		"columns": thumbnailSheetColumns, "rows": thumbnailSheetRows,
		"image_url": imageURL,
	}
	if validThumbnailSheet(source.path) {
		response["status"] = "ready"
		httpapi.WriteJSON(w, 200, response)
		return
	}
	if _, err := locateFFmpeg(); err != nil {
		response["status"] = "unavailable"
		response["reason"] = "FFmpeg не найден"
		httpapi.WriteJSON(w, 200, response)
		return
	}
	a.thumbnailSheetMu.Lock()
	if a.thumbnailSheetActive == nil {
		a.thumbnailSheetActive = map[string]bool{}
	}
	if a.thumbnailSheetFailed == nil {
		a.thumbnailSheetFailed = map[string]time.Time{}
	}
	blocked := time.Since(a.thumbnailSheetFailed[source.fingerprint]) < 90*time.Second
	if blocked {
		a.thumbnailSheetMu.Unlock()
		response["status"] = "unavailable"
		response["reason"] = "Не удалось подготовить лист миниатюр"
		httpapi.WriteJSON(w, 200, response)
		return
	}
	if !a.thumbnailSheetActive[id] && len(a.thumbnailSheetActive) < 3 {
		a.thumbnailSheetActive[id] = true
		go a.generateThumbnailSheet(source)
	}
	a.thumbnailSheetMu.Unlock()
	response["status"] = "preparing"
	httpapi.WriteJSON(w, 200, response)
}

func (a *API) generateThumbnailSheet(src thumbnailSheetSource) {
	var failure bool
	defer func() {
		a.thumbnailSheetMu.Lock()
		delete(a.thumbnailSheetActive, src.id)
		if failure {
			a.thumbnailSheetFailed[src.fingerprint] = time.Now()
		}
		a.thumbnailSheetMu.Unlock()
	}()
	baseCtx := context.Background()
	if a.manager != nil && a.manager.root != nil {
		baseCtx = a.manager.root
	}
	ctx, cancel := context.WithTimeout(baseCtx, 18*time.Minute)
	defer cancel()
	select {
	case thumbnailSheetSlots <- struct{}{}:
		defer func() { <-thumbnailSheetSlots }()
	case <-ctx.Done():
		failure = true
		return
	}
	if validThumbnailSheet(src.path) {
		return
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		failure = true
		return
	}
	if err := os.MkdirAll(filepath.Dir(src.path), 0700); err != nil {
		failure = true
		return
	}
	temp := src.path + ".pending.jpg"
	defer os.Remove(temp)
	filter := fmt.Sprintf("fps=1/%d:round=up,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,tile=%dx%d:nb_frames=%d",
		src.step, thumbnailSheetFrameWidth, thumbnailSheetFrameHeight, thumbnailSheetFrameWidth, thumbnailSheetFrameHeight,
		thumbnailSheetColumns, thumbnailSheetRows, thumbnailMaxSlots)
	cmd := backgroundCommandContext(ctx, ffmpeg,
		"-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "1",
		"-skip_frame", "nokey", "-i", src.media,
		"-an", "-sn", "-vf", filter,
		"-frames:v", "1", "-q:v", "7", "-update", "1", "-y", temp)
	if err = cmd.Run(); err != nil || !validThumbnailSheet(temp) {
		failure = true
		return
	}
	latest, err := os.Lstat(src.media)
	if err != nil || !latest.Mode().IsRegular() || latest.Size() != src.size || !latest.ModTime().Equal(src.modified) {
		failure = true
		return
	}
	if err := os.Rename(temp, src.path); err != nil {
		if !validThumbnailSheet(src.path) {
			failure = true
		}
		return
	}
	// Delete only obsolete sheets belonging to this derived private cache.
	entries, _ := os.ReadDir(filepath.Dir(src.path))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == filepath.Base(src.path) || !strings.HasSuffix(name, "-sheet.jpg") || len(name) != len(src.fingerprint)+len("-sheet.jpg") {
			continue
		}
		if _, err := hex.DecodeString(strings.TrimSuffix(name, "-sheet.jpg")); err == nil {
			_ = os.Remove(filepath.Join(filepath.Dir(src.path), name))
		}
	}
}
