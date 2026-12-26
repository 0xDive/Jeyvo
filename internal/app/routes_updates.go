package app

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/updater"
)

// Update management is deliberately local-only: a remote streaming dashboard
// must never be able to download and execute installer binaries on the host.
func (a *API) routeUpdates(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/updates" && path != "/api/updates/check" && path != "/api/updates/download" && path != "/api/updates/install" && path != "/api/updates/preferences" && path != "/api/updates/file" {
		return false
	}
	if a.remote {
		httpapi.WriteError(w, 403, "Управление обновлениями доступно только локально")
		return true
	}
	if a.updates == nil {
		httpapi.WriteError(w, 503, "Обновления недоступны")
		return true
	}
	if path == "/api/updates/file" {
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод недоступен")
			return true
		}
		file, _, _, err := a.updates.VerifiedPackage()
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(file)+`"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, file)
		return true
	}
	if r.Method == http.MethodGet && path == "/api/updates" {
		snapshot := a.updates.Snapshot()
		httpapi.WriteJSON(w, 200, map[string]any{"update": snapshot, "install_safe": a.canInstallUpdate()})
		return true
	}
	if r.Method != http.MethodPost || path == "/api/updates" {
		httpapi.WriteError(w, 405, "Метод недоступен")
		return true
	}
	patch, err := httpapi.DecodePatch(r)
	if err != nil || (path != "/api/updates/preferences" && len(patch) != 0) {
		httpapi.WriteError(w, 400, "Ожидается пустой JSON-объект")
		return true
	}
	switch path {
	case "/api/updates/preferences":
		raw, ok := patch["auto_download"]
		if !ok || len(patch) != 1 || (string(raw) != "true" && string(raw) != "false") {
			httpapi.WriteError(w, 400, "Ожидается auto_download: true или false")
			return true
		}
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err != nil {
			httpapi.WriteError(w, 400, "Неверное значение настройки")
			return true
		}
		if err := a.updates.SetAutoDownload(enabled); err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"update": a.updates.Snapshot()})
	case "/api/updates/check":
		go func() {
			ctx, cancel := context.WithTimeout(a.manager.root, 25*time.Second)
			defer cancel()
			_ = a.updates.Check(ctx)
		}()
		httpapi.WriteJSON(w, 202, map[string]any{"accepted": true})
	case "/api/updates/download":
		go func() {
			ctx, cancel := context.WithTimeout(a.manager.root, 35*time.Minute)
			defer cancel()
			_ = a.updates.Download(ctx)
		}()
		httpapi.WriteJSON(w, 202, map[string]any{"accepted": true})
	case "/api/updates/install":
		if !a.canInstallUpdate() {
			httpapi.WriteError(w, 409, "Идёт запись или обработка видео. Завершите активные задачи перед установкой обновления")
			return true
		}
		file, method, checksum, err := a.updates.VerifiedPackageFor(r.Header.Get("X-Jeyvo-Package"))
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		// Only native installers, systemd and AppImage can perform an in-place
		// update. Portable ZIP files are downloaded for manual replacement.
		if method == "manual" {
			httpapi.WriteError(w, 409, "Portable ZIP: обновление требует ручной установки (данные остаются в прежней папке)")
			return true
		}
		if !a.canInstallUpdate() {
			httpapi.WriteError(w, 409, "Пока проверялся пакет, началась запись или обработка")
			return true
		}
		stopAfterResponse, err := updater.Launch(file, method, checksum)
		if err != nil {
			httpapi.WriteError(w, 500, err.Error())
			return true
		}
		if method == "macos-installer" {
			a.updates.SetState("installer_opened")
		} else {
			a.updates.SetState("installing")
		}
		httpapi.WriteJSON(w, 202, map[string]any{"accepted": true, "installer_opened": method == "macos-installer"})
		if stopAfterResponse && a.manager.requestStop != nil {
			// Leave enough time for the HTTP response to reach the local UI.
			go func() {
				select {
				case <-time.After(1200 * time.Millisecond):
					a.manager.requestStop()
				case <-a.manager.root.Done():
				}
			}()
		}
	}
	return true
}

func (a *API) canInstallUpdate() bool {
	if a.manager == nil || a.manager.queue == nil || a.manager.queueErr != nil {
		return false
	}
	active, queued := a.manager.captureGate.Counts()
	if active != 0 || queued != 0 {
		return false
	}
	for _, job := range a.manager.queue.List() {
		if (job.State == jobs.Running || job.State == jobs.Cancelling) ||
			(jobs.IsMedia(job.Kind) && job.State == jobs.Pending) {
			return false
		}
	}
	return true
}
