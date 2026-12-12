package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// Thumbnails are derived, never downloaded from an arbitrary user URL.
// They are generated only for already-indexed local video files and cached.
var posterSlots = make(chan struct{}, 2)
var posterLocks sync.Map // per-record lock avoids racing rename/cache generation

func (a *API) poster(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	media, err := a.recordingFile(id)
	if err != nil {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	stat, err := os.Stat(media)
	if err != nil || !stat.Mode().IsRegular() {
		httpapi.WriteError(w, 404, "Видеофайл недоступен")
		return
	}
	sum := sha256.Sum256([]byte(id))
	cacheDir := filepath.Join(filepath.Dir(a.store.file), "posters")
	// Lists, library covers and wide previews use separate cached frames.
	key := hex.EncodeToString(sum[:])
	scale, quality := "scale=320:-2", "6"
	switch r.URL.Query().Get("size") {
	case "cover":
		key += "-cover"
		scale, quality = "scale='min(640,iw)':-2", "3"
	case "wide":
		key += "-wide"
		scale, quality = "scale='min(1280,iw)':-2", "3"
	}
	path := filepath.Join(cacheDir, key+".jpg")
	if info, e := os.Stat(path); e == nil && info.Size() > 0 && !info.ModTime().Before(stat.ModTime()) {
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, path)
		return
	}
	lockAny, _ := posterLocks.LoadOrStore(key, &sync.Mutex{})
	lock := lockAny.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	if info, e := os.Stat(path); e == nil && info.Size() > 0 && !info.ModTime().Before(stat.ModTime()) {
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, path)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	select {
	case posterSlots <- struct{}{}:
		defer func() { <-posterSlots }()
	case <-ctx.Done():
		httpapi.WriteError(w, 503, "Создание миниатюры заняло слишком много времени")
		return
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		httpapi.WriteError(w, 404, "Миниатюры требуют FFmpeg")
		return
	}
	if err = os.MkdirAll(cacheDir, 0700); err != nil {
		httpapi.WriteError(w, 500, "Каталог миниатюр недоступен")
		return
	}
	temp := path + ".generating.jpg"
	defer os.Remove(temp)
	// Short recordings may have no frame at second 3 (or even second 1).
	// Try a representative frame, then fall back to the first available one.
	created := false
	for _, seek := range []string{"00:00:01", "00:00:00"} {
		cmd := backgroundCommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-ss", seek, "-i", media, "-frames:v", "1", "-vf", scale, "-q:v", quality, "-y", temp)
		if err := cmd.Run(); err == nil {
			created = true
			break
		}
	}
	if !created {
		httpapi.WriteError(w, 503, "Не удалось создать миниатюру")
		return
	}
	info, err := os.Stat(temp)
	if err != nil || info.Size() == 0 {
		httpapi.WriteError(w, 503, "Миниатюра недоступна")
		return
	}
	// os.Rename cannot replace an existing destination on Windows.
	_ = os.Remove(path)
	if err = os.Rename(temp, path); err != nil {
		httpapi.WriteError(w, 503, "Не удалось сохранить миниатюру")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, path)
}
