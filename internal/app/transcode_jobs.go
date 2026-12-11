package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

type transcodeRequest struct {
	Encoder   string   `json:"encoder"`
	Qualities []string `json:"qualities"`
	CRF       int      `json:"crf"`
	Threads   int      `json:"threads"`
}

func transcodeDir(path string, opts transcodeRequest) string {
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	return fmt.Sprintf("%s.h265-%s-q%d", stem, opts.Encoder, opts.CRF)
}

// H.265 processing is a child mode of the same executable, not a separate
// binary. The child starts only mediacli.Run; it never opens the recording
// server or acquires the recorder instance lock.
func mediaBinary() (string, error) {
	return os.Executable()
}
func validMediaRequest(q transcodeRequest) error {
	return mediaprocess.Validate(mediaprocess.Options{Input: "placeholder.mp4", OutputDir: "placeholder", Qualities: q.Qualities, Encoder: q.Encoder, CRF: q.CRF, Threads: q.Threads})
}
func checkedMediaSource(state DiskState, id string) (string, error) {
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		return "", os.ErrNotExist
	}
	for _, rec := range state.Recordings {
		if rec.ID != id {
			continue
		}
		if rec.Status == "recording" || rec.Status == "finalizing" {
			return "", errors.New("нельзя перекодировать во время записи")
		}
		if rec.Status != "done" && rec.Status != "incomplete" && rec.Status != "stopped" {
			return "", errors.New("запись ещё не готова")
		}
		if len(rec.Files) != 1 {
			return "", errors.New("для обработки нужен один готовый видеофайл; сначала соберите части")
		}
		root, err := filepath.Abs(rootForRecord(rec, state.Settings))
		if err != nil {
			return "", err
		}
		path, err := validateDeletePath(rec.Files[0].Path, root)
		if err != nil {
			return "", fmt.Errorf("небезопасный или отсутствующий исходник: %w", err)
		}
		return path, nil
	}
	return "", os.ErrNotExist
}
func (a *API) queueTranscode(id string, q transcodeRequest) error {
	if err := validMediaRequest(q); err != nil {
		return err
	}
	if a.manager.queue == nil {
		return errors.New("очередь недоступна")
	}
	if _, err := checkedMediaSource(a.store.read(), id); err != nil {
		return err
	}
	if _, err := mediaBinary(); err != nil {
		return err
	}
	for _, j := range a.manager.queue.List() {
		if j.RecordID == id && (j.Kind == jobs.Transcode || j.Kind == jobs.Finalize || j.Kind == jobs.Repair) && (j.State == jobs.Pending || j.State == jobs.Running || j.State == jobs.Cancelling) {
			return errors.New("запись уже ожидает обработки")
		}
	}
	idJob, err := uniqueMediaJobID("transcode")
	if err != nil {
		return err
	}
	body, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = a.manager.queue.Enqueue(jobs.Job{ID: idJob, Kind: jobs.Transcode, RecordID: id, Body: string(body)})
	return err
}

// Preserve the child-process boundary even though the executable is unified.
// This prevents CLI transcodes from opening the recorder's state or starting
// capture services, and permits cancellation of an FFmpeg process tree.
func mediaCommandArgs(source, outdir string, q transcodeRequest) []string {
	return []string{"media", "--input", source, "--output-dir", outdir, "--encoder", q.Encoder,
		"--qualities", strings.Join(q.Qualities, ","), "--crf", strconv.Itoa(q.CRF),
		"--threads", strconv.Itoa(q.Threads), "--json-progress"}
}

func (m *Manager) runTranscode(ctx context.Context, job jobs.Job) error {
	var q transcodeRequest
	if err := json.Unmarshal([]byte(job.Body), &q); err != nil {
		return err
	}
	if err := validMediaRequest(q); err != nil {
		return err
	}
	source, err := checkedMediaSource(m.store.read(), job.RecordID)
	if err != nil {
		return err
	}
	binary, err := mediaBinary()
	if err != nil {
		return err
	}
	outdir := transcodeDir(source, q)
	// A malicious pre-created symlink must not redirect a local API job outside
	// the protected recordings tree (the standalone CLI may use custom paths).
	if fi, e := os.Lstat(outdir); e == nil && (!fi.IsDir() || fi.Mode()&os.ModeSymlink != 0) {
		return errors.New("папка качества содержит ссылку или файл")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	return mediaprocess.RunChild(ctx, binary, mediaCommandArgs(source, outdir, q), func(e mediaprocess.Event) {
		p := Progress{Percent: e.Percent, Seconds: e.Seconds, Speed: e.Speed, Bytes: e.Bytes, UpdatedAt: time.Now().UTC(), Variant: e.Variant}
		m.setJobProgress(job.ID, p)
	}, redactDiagnostics)
}

// The web UI reads metadata, but files are not served via an arbitrary path.
func (a *API) recordingVariants(id string) (map[string]any, error) {
	source, err := checkedMediaSource(a.store.read(), id)
	if err != nil {
		return nil, err
	}
	jobsList := a.manager.queue.List()
	// Prefer the most recently submitted transcoding settings; do not expose
	// source paths or arbitrary manifest keys from disk to a remote client.
	for _, j := range jobsList {
		if j.RecordID != id || j.Kind != jobs.Transcode {
			continue
		}
		var opts transcodeRequest
		if json.Unmarshal([]byte(j.Body), &opts) != nil || validMediaRequest(opts) != nil {
			continue
		}
		manifest, err := mediaprocess.ReadManifest(transcodeDir(source, opts))
		if err != nil {
			continue
		}
		if !mediaprocess.ManifestMatches(manifest, source, opts.Encoder, opts.CRF) {
			continue
		}
		variants := make([]map[string]any, 0, len(manifest.Variants))
		for quality, v := range manifest.Variants {
			if quality != "source" && quality != "1080" && quality != "720" && quality != "480" && quality != "360" {
				continue
			}
			target := filepath.Join(transcodeDir(source, opts), quality+".mp4")
			stat, e := os.Lstat(target)
			if e != nil || !stat.Mode().IsRegular() || stat.Size() != v.Bytes {
				continue
			}
			variants = append(variants, map[string]any{"quality": quality, "bytes": v.Bytes, "width": v.Width, "height": v.Height})
		}
		return map[string]any{"variants": variants, "encoder": opts.Encoder, "crf": opts.CRF}, nil
	}
	return map[string]any{"variants": []any{}}, nil
}

// Only verified manifest entries are downloadable; never accept filesystem paths
// from the caller, or expose incomplete .partial files.
func (a *API) serveRecordingVariant(w http.ResponseWriter, r *http.Request, id, quality string) {
	if quality != "source" && quality != "1080" && quality != "720" && quality != "480" && quality != "360" {
		httpapi.WriteError(w, 404, "Вариант не найден")
		return
	}
	source, err := checkedMediaSource(a.store.read(), id)
	if err != nil {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	state := a.store.read()
	var root string
	for _, rec := range state.Recordings {
		if rec.ID == id {
			root, _ = filepath.Abs(rootForRecord(rec, state.Settings))
			break
		}
	}
	for _, job := range a.manager.queue.List() {
		if job.RecordID != id || job.Kind != jobs.Transcode {
			continue
		}
		var opts transcodeRequest
		if json.Unmarshal([]byte(job.Body), &opts) != nil || validMediaRequest(opts) != nil {
			continue
		}
		dir := transcodeDir(source, opts)
		manifest, e := mediaprocess.ReadManifest(dir)
		if e != nil || !mediaprocess.ManifestMatches(manifest, source, opts.Encoder, opts.CRF) {
			continue
		}
		entry, ok := manifest.Variants[quality]
		if !ok || entry.File != quality+".mp4" {
			continue
		}
		path, e := validateDeletePath(filepath.Join(dir, quality+".mp4"), root)
		if e != nil {
			continue
		}
		f, e := os.Open(path)
		if e != nil {
			continue
		}
		st, e := f.Stat()
		if e != nil || st.Size() != entry.Bytes || !st.Mode().IsRegular() {
			f.Close()
			continue
		}
		w.Header().Set("Content-Type", "video/mp4")
		if r.URL.Query().Get("play") == "1" {
			w.Header().Set("Content-Disposition", "inline")
		} else {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", quality+".mp4"))
		}
		http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
		f.Close()
		return
	}
	httpapi.WriteError(w, 404, "Готовый вариант качества не найден")
}
