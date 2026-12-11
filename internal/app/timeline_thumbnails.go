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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// Frame previews are generated on demand at ~120 evenly-spaced positions,
// regardless of VOD duration. A 12-hour stream does NOT trigger thousands of
// transcodes or create a second full video. Only indexed local media is read.
const thumbnailMaxSlots = 120

func timelineThumbnailStep(duration float64) int64 {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0
	}
	step := int64(math.Ceil(duration / thumbnailMaxSlots))
	if step < 10 {
		step = 10
	}
	return step
}

func (a *API) recordingThumbnail(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	// Do not accept duration, path or URL from the browser. All media paths and
	// available time ranges are resolved from the server's recording index.
	raw := r.URL.Query().Get("at")
	at, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || at < 0 || at > 7*24*3600 {
		httpapi.WriteError(w, http.StatusBadRequest, "Неверный таймкод")
		return
	}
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
		httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
		return
	}
	media, err := a.recordingFile(id)
	if err != nil {
		httpapi.WriteError(w, http.StatusNotFound, "Видео недоступно")
		return
	}
	info, err := os.Lstat(media)
	if err != nil || !info.Mode().IsRegular() {
		httpapi.WriteError(w, http.StatusNotFound, "Видеофайл недоступен")
		return
	}
	duration := rec.DurationSeconds
	if rec.Verification.DurationSeconds > 0 && rec.Verification.DurationSeconds > duration {
		duration = rec.Verification.DurationSeconds
	}
	if len(rec.Files) == 1 && rec.Files[0].Duration > duration {
		duration = rec.Files[0].Duration
	}
	step := timelineThumbnailStep(duration)
	if step == 0 || at > int64(math.Ceil(duration)) || at/step >= thumbnailMaxSlots {
		httpapi.WriteError(w, http.StatusBadRequest, "Таймкод за пределами записи")
		return
	}
	slot := at / step
	target := math.Min(math.Max(0, duration-math.Min(1, duration/2)), (float64(slot)+.5)*float64(step))
	// The derived identity includes the actual video file, its size and high
	// precision modification date. Switching to a repaired MP4 invalidates
	// the cache without a manual refresh or guessing a URL.
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", id, media, info.Size(), info.ModTime().UnixNano())))
	fingerprint := hex.EncodeToString(digest[:])
	idDigest := sha256.Sum256([]byte(id))
	directory := filepath.Join(filepath.Dir(a.store.file), "thumbnails", hex.EncodeToString(idDigest[:]))
	name := fmt.Sprintf("%s-%03d.jpg", fingerprint, slot)
	targetFile := filepath.Join(directory, name)
	// A cached, regular JPEG can be served without invoking FFmpeg.
	serve := func() bool {
		st, e := os.Lstat(targetFile)
		if e != nil || !st.Mode().IsRegular() || st.Size() < 16 || st.Size() > 2<<20 {
			return false
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=120")
		http.ServeFile(w, r, targetFile)
		return true
	}
	if serve() {
		return
	}
	// Re-use the poster concurrency limit. Lock on record, not on arbitrary
	// user-supplied timestamps, so there is no unbounded mutex-map growth.
	lockAny, _ := posterLocks.LoadOrStore("thumb:"+id, &sync.Mutex{})
	lock := lockAny.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	if serve() {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	select {
	case posterSlots <- struct{}{}:
		defer func() { <-posterSlots }()
	case <-ctx.Done():
		httpapi.WriteError(w, http.StatusServiceUnavailable, "Создание кадра заняло слишком много времени")
		return
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		httpapi.WriteError(w, 503, "Миниатюры требуют FFmpeg")
		return
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		httpapi.WriteError(w, 503, "Нет доступа к кешу миниатюр")
		return
	}
	// One generation per video identity. Never use client-supplied paths to
	// delete files. Cleaning this small, private directory also removes old
	// snapshots after a video has been replaced on disk.
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), fingerprint+"-") || !strings.HasSuffix(entry.Name(), ".jpg") {
			continue
		}
		if len(entry.Name()) == 72 && strings.Count(entry.Name(), "-") == 1 {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
	pending := targetFile + ".pending.jpg"
	defer os.Remove(pending)
	// A valid media file can have sparse keyframes or a broken tail. FFmpeg
	// sometimes exits 0 without writing an image; explicitly verify output
	// and retry once nearer the beginning of the SAME preview interval.
	// Never claim that a frame from an unrelated position is the seek target.
	created := false
	for i, atSeconds := range []float64{target, float64(slot)*float64(step) + .15} {
		if i > 0 && math.Abs(atSeconds-target) < .2 {
			break
		}
		_ = os.Remove(pending)
		cmd := backgroundCommandContext(ctx, ffmpeg,
			"-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "1",
			"-ss", fmt.Sprintf("%.3f", atSeconds), "-i", media,
			"-an", "-sn", "-frames:v", "1",
			"-vf", "scale=320:180:force_original_aspect_ratio=decrease,pad=320:180:(ow-iw)/2:(oh-ih)/2",
			"-pix_fmt", "yuvj420p", "-threads:v", "1", "-q:v", "6", "-update", "1", "-y", pending)
		if cmd.Run() != nil {
			continue
		}
		thumbInfo, err := os.Lstat(pending)
		if err == nil && thumbInfo.Mode().IsRegular() && thumbInfo.Size() >= 16 && thumbInfo.Size() <= 2<<20 {
			created = true
			break
		}
	}
	if !created {
		httpapi.WriteError(w, http.StatusServiceUnavailable, "Не удалось извлечь кадр: видео или FFmpeg недоступны")
		return
	}
	latest, err := os.Lstat(media)
	if err != nil || !latest.Mode().IsRegular() || latest.Size() != info.Size() || !latest.ModTime().Equal(info.ModTime()) {
		httpapi.WriteError(w, 503, "Видеофайл изменился во время подготовки кадра")
		return
	}
	if err := os.Rename(pending, targetFile); err != nil {
		httpapi.WriteError(w, 503, "Не удалось сохранить миниатюру")
		return
	}
	if !serve() {
		httpapi.WriteError(w, 503, "Кадр недоступен")
	}
}
