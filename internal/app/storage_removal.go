package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

// Findings are references into a fresh server scan, never client-supplied paths.
func markRemovalGroups(scan *StorageInventory, state DiskState) {
	managed := map[string]bool{}
	for _, rec := range state.Recordings {
		for stem := range bundleStems(rec) {
			managed[strings.ToLower(stem)] = true
		}
	}
	for i := range scan.Findings {
		f := &scan.Findings[i]
		if f.Kind != "untracked" && f.Kind != "recoverable" {
			continue
		}
		path := filepath.Join(scan.Root, f.Path)
		key := "file:" + path
		stem := generatedStem(path)
		if stem != "" {
			name := filepath.Base(path)
			if filepath.Base(filepath.Dir(path)) == ".recovery" {
				name = strings.TrimSuffix(name, ".json")
			}
			if !numberedMedia.MatchString(name) || managed[strings.ToLower(stem)] {
				continue
			}
			key = "parts:" + stem
		} else if f.Kind == "recoverable" {
			name := strings.ToLower(path)
			if !strings.HasSuffix(name, ".partial.mp4") && !strings.HasSuffix(name, ".joining.mp4") && !strings.HasSuffix(name, ".joining.mov") && !numberedMedia.MatchString(filepath.Base(name)) {
				continue
			}
		}
		f.RemovalID = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	}
}

func (a *API) handleStorageRemoval(w http.ResponseWriter, r *http.Request) {
	body, err := httpapi.DecodePatch(r)
	var ids []string
	var token, jobID string
	for k, v := range body {
		if err != nil {
			break
		}
		switch k {
		case "ids":
			err = json.Unmarshal(v, &ids)
		case "job_id":
			err = json.Unmarshal(v, &jobID)
		case "token":
			err = json.Unmarshal(v, &token)
		default:
			err = errors.New("Неизвестный параметр")
		}
	}
	execute := strings.HasSuffix(r.URL.Path, "/execute")
	if err != nil || len(ids) > 600 || (len(ids) == 0) == (jobID == "") || execute != (token != "") {
		httpapi.WriteError(w, 400, "Выберите файлы или задачу и подтвердите список")
		return
	}
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	plan, recordID, err := a.detachedPlan(r, ids, jobID)
	if err != nil {
		httpapi.WriteError(w, 409, err.Error())
		return
	}
	if !execute {
		httpapi.WriteJSON(w, 200, plan)
		return
	}
	if token != plan.Token {
		httpapi.WriteError(w, 409, staleRemoval.Error())
		return
	}
	files, err := plan.paths()
	if err != nil {
		httpapi.WriteError(w, 409, err.Error())
		return
	}
	message := "Задачи удалены. Связанных файлов не найдено"
	if len(files) > 0 {
		message, err = a.deleteFilesLocked(plan.Root, token, files, true, nil)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return
		}
	}
	if recordID != "" {
		if err := a.removeFinishedJobs(recordID); err != nil {
			httpapi.WriteError(w, 409, "Не удалось убрать задачи. Обновите список")
			return
		}
	}
	httpapi.WriteJSON(w, 200, map[string]any{"ok": true, "message": message})
}

func (a *API) detachedPlan(r *http.Request, ids []string, jobID string) (removalPlan, string, error) {
	state := a.store.read()
	root := state.Settings.RecordingsDir
	var empty removalPlan
	var files []string
	var recordID string
	key := ""
	if jobID != "" {
		if a.manager.queue == nil {
			return empty, "", errors.New("Очередь недоступна")
		}
		job, err := a.manager.queue.Get(jobID)
		if err != nil || !jobs.IsMedia(job.Kind) || job.RecordID == "" {
			return empty, "", errors.New("Задача не найдена")
		}
		recordID = job.RecordID
		if _, ok := findRecordByID(state.Recordings, recordID); ok {
			return empty, "", errors.New("Откройте запись в медиатеке")
		}
		if _, err := a.store.loadTrash(recordID); !os.IsNotExist(err) {
			return empty, "", errors.New("Запись в корзине. Откройте «Медиатека → Корзина» для окончательного удаления")
		}
		files, err = recoveredCopies(root, recordID)
		if err != nil {
			return empty, "", err
		}
		var keys []string
		for _, j := range a.manager.queue.List() {
			if j.RecordID != recordID || !jobs.IsMedia(j.Kind) {
				continue
			}
			if j.State != jobs.Done && j.State != jobs.Failed {
				return empty, "", errors.New("Сначала завершите обработку записи")
			}
			keys = append(keys, fmt.Sprintf("%s/%s/%d", j.ID, j.State, j.UpdatedAt.UnixNano()))
			if !validSearchID(j.ID) || !validSearchID(recordID) {
				return empty, "", errors.New("Неверный ID задачи")
			}
			if j.Kind == jobs.ImportVOD {
				var req vodImportRequest
				if json.Unmarshal([]byte(j.Body), &req) != nil || !req.Video {
					continue
				}
				id, err := parseVODURL(req.URL)
				if err != nil {
					continue
				}
				if req.Root != "" && !sameFilePath(req.Root, root) {
					return empty, "", errors.New("Папка импорта изменилась. Проверьте прежнее хранилище")
				}
				folder := filepath.Join(root, "Импорт VOD", id.Platform)
				output := filepath.Join(folder, id.Platform+"-"+id.ID+"-"+j.ID+".mp4")
				files = append(files, output, output+".building.mp4", output+".remux.part", output+".joining.part")
				for _, ext := range []string{".ts", ".mp4"} {
					path := filepath.Join(folder, ".jeyvo-vod-"+j.ID+ext)
					files = append(files, path, path+".partial", path+".partial.checkpoint.json")
				}
			}
			if j.Kind == jobs.Clip {
				for _, dir := range []string{"Jeyvo_Clips", "Twitch_Clips"} {
					files = append(files, filepath.Join(root, dir, recordID, "clip-"+j.ID+".mp4"))
				}
			}
		}
		sort.Strings(keys)
		key = recordID + ":" + strings.Join(keys, ",")
	} else {
		for _, rec := range state.Recordings {
			if rec.Status == "recording" || rec.Status == "finalizing" {
				return empty, "", errors.New("Дождитесь окончания записи и сборки видео")
			}
		}
		if a.manager.queue != nil {
			for _, j := range a.manager.queue.List() {
				if jobs.IsMedia(j.Kind) && j.State != jobs.Failed && j.State != jobs.Done {
					return empty, "", errors.New("Дождитесь завершения обработки или отмените задачи в очереди")
				}
			}
		}
		scan, err := a.manager.scanStorage(r.Context())
		if err != nil {
			return empty, "", err
		}
		root = scan.Root
		selected := map[string]bool{}
		for _, id := range ids {
			if id == "" {
				return empty, "", staleRemoval
			}
			selected[id] = false
		}
		// The report is capped at 600 rows. Expand the exact selected
		// recording directories even when their last parts did not fit.
		for _, f := range scan.Findings {
			if done, ok := selected[f.RemovalID]; !ok || done {
				continue
			}
			selected[f.RemovalID] = true
			path := filepath.Join(root, f.Path)
			if stem := generatedStem(path); stem != "" {
				parts, err := generatedParts(root, stem)
				if err != nil {
					return empty, "", err
				}
				files = append(files, parts...)
			} else {
				files = append(files, path)
			}
		}
		for _, found := range selected {
			if !found {
				return empty, "", staleRemoval
			}
		}
		sort.Strings(ids)
		key = strings.Join(ids, ",")
	}
	if err := protectOtherRecordings(state, "", nil, files); err != nil {
		return empty, "", err
	}
	plan, err := makeRemovalPlan(root, key, files)
	if err == nil && jobID == "" && len(plan.Files) != len(files) {
		err = staleRemoval
	}
	return plan, recordID, err
}
