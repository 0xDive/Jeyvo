package app

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

func (a *API) recordingFile(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		return "", os.ErrNotExist
	}
	for _, rec := range a.store.read().Recordings {
		if rec.ID != id {
			continue
		}
		if len(rec.Files) != 1 || (rec.Status != "done" && rec.Status != "stopped" && rec.Status != "incomplete") {
			break
		}
		path := rec.Files[0].Path
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".mp4" && ext != ".mov" && ext != ".ts" {
			break
		}
		return path, nil
	}
	return "", os.ErrNotExist
}
func (a *API) recordingAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if action == "thumbnail" {
		a.recordingThumbnail(w, r, id)
		return
	}
	if action == "poster" {
		a.poster(w, r, id)
		return
	}
	// Browsers cannot open a file manager on the client machine. The GET
	// request supplies an actual path and the host capabilities; POST is an
	// explicit, best-effort action on the Jeyvo host (never a promise that a
	// visible desktop window appeared).
	if action == "reveal" {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			httpapi.WriteError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
			return
		}
		if r.Method == http.MethodPost {
			if _, err := httpapi.DecodePatch(r); err != nil {
				httpapi.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		path, err := a.recordingRevealTarget(id)
		if err != nil {
			httpapi.WriteError(w, http.StatusNotFound, "Папка записи недоступна на компьютере с Jeyvo")
			return
		}
		folder := filepath.Dir(path)
		if r.Method == http.MethodGet {
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{
				"folder":           folder,
				"host_os":          runtime.GOOS,
				"can_open_on_host": canOpenHostFileManager(),
			})
			return
		}
		if !canOpenHostFileManager() {
			httpapi.WriteError(w, http.StatusConflict, "Jeyvo запущен без доступного рабочего стола. Откройте папку по указанному пути на компьютере с Jeyvo.")
			return
		}
		if err := openHostFileManager(folder); err != nil {
			httpapi.WriteError(w, http.StatusServiceUnavailable, "Не удалось передать команду файловому менеджеру. Используйте путь к папке на компьютере с Jeyvo.")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"ok": true, "status": "requested", "folder": folder,
			"message": "Команда передана файловому менеджеру на компьютере с Jeyvo. Появление окна не подтверждено.",
		})
		return
	}

	path, err := a.recordingFile(id)
	if err != nil {
		httpapi.WriteError(w, 404, "Видео не найдено")
		return
	}
	if action == "video" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		f, err := os.Open(path)
		if err != nil {
			httpapi.WriteError(w, 404, "Файл недоступен")
			return
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || stat.IsDir() {
			httpapi.WriteError(w, 404, "Файл недоступен")
			return
		}
		contentType := "video/mp4"
		switch strings.ToLower(filepath.Ext(path)) {
		case ".mov":
			contentType = "video/quicktime"
		case ".ts":
			contentType = "video/mp2t"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, filepath.Base(path), stat.ModTime(), f)
		return
	}
	httpapi.WriteError(w, 405, "Метод не поддерживается")
}

// recordingRevealTarget returns a real, accessible path for the file manager.
// The user can open a recording with multiple TS parts or with only source
// files, not just a single finalized MP4. This launches on the Jeyvo host;
// browsers on another device cannot launch a local desktop file manager.
func (a *API) recordingRevealTarget(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		return "", os.ErrNotExist
	}
	for _, rec := range a.store.read().Recordings {
		if rec.ID != id {
			continue
		}
		for _, parts := range [][]Part{rec.Files, rec.SourceFiles} {
			for _, part := range parts {
				if strings.TrimSpace(part.Path) == "" {
					continue
				}
				info, err := os.Stat(part.Path)
				if err == nil && !info.IsDir() {
					return part.Path, nil
				}
			}
		}
		return "", os.ErrNotExist
	}
	return "", os.ErrNotExist
}
