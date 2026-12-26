package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
)

// recordReport builds a bounded, privacy-conscious diagnostic bundle for one
// recorded broadcast. It NEVER embeds the actual video, chat, raw FFmpeg
// command-line, filesystem paths, signed HLS URLs or queue bodies.
func (a *API) recordReport(recordID string) ([]byte, error) {
	if len(recordID) == 0 || len(recordID) > 128 {
		return nil, os.ErrNotExist
	}
	var rec *Record
	for _, r := range a.store.read().Recordings {
		if r.ID == recordID {
			copy := r
			rec = &copy
			break
		}
	}
	if rec == nil {
		return nil, os.ErrNotExist
	}
	journal, err := a.manager.diagnostics.List(MonitorEventFilter{RecordID: recordID, Limit: 3000})
	if err != nil {
		return nil, err
	}
	var jobRows []map[string]any
	if a.manager.queue != nil {
		for _, j := range a.manager.queue.List() {
			if j.RecordID != recordID {
				continue
			}
			jobRows = append(jobRows, map[string]any{"id": j.ID, "kind": j.Kind, "state": j.State, "attempts": j.Attempts,
				"created_at": j.CreatedAt, "updated_at": j.UpdatedAt, "last_error": redactDiagnostics(j.LastError), "resolved_at": j.ResolvedAt})
			if len(jobRows) >= 300 {
				break
			}
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	put := func(name string, data any) error {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		return json.NewEncoder(f).Encode(data)
	}
	verification := rec.Verification
	verification.Warning = redactDiagnostics(verification.Warning)
	settings := a.store.read().Settings
	env := map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "cpu_threads": runtime.GOMAXPROCS(0), "reserve_gib": settings.MinFreeGB, "verify_mode": settings.VerifyMode, "gpu_backend": settings.GPUBackend, "encode_profile": settings.EncodeProfile, "hardware_decode": settings.HardwareDecode}
	if free, e := availableDiskSpace(rootForRecord(*rec, settings)); e == nil {
		env["free_bytes"] = free
	}
	if a.updates != nil {
		env["version"] = a.updates.Snapshot().Current
	}
	if cache := a.manager.hardware; cache != nil {
		cache.mu.Lock()
		saved := cache.saved
		cache.mu.Unlock()
		if !saved.CheckedAt.IsZero() {
			caps := saved.Capabilities
			env["tools_checked_at"] = saved.CheckedAt
			env["ffmpeg"] = caps.FFmpegPresent
			env["ffprobe"] = caps.FFprobePresent
			env["nvenc_h264"] = caps.NVENCH264
			env["videotoolbox_h264"] = caps.VideoToolbox264
		}
	}
	if err = put("recording.json", map[string]any{
		"environment": env,
		"id":          rec.ID, "status": rec.Status, "capture_end_state": rec.CaptureEndState,
		"started_at": rec.StartedAt, "ended_at": rec.EndedAt, "duration_seconds": rec.DurationSeconds,
		"bytes": rec.Bytes, "missing_segments": rec.MissingSegments, "segment_retries": rec.SegmentRetries,
		"recovered_segments": rec.RecoveredSegments, "reconnects": rec.Reconnects, "verification": verification,
		"reason": redactDiagnostics(rec.Reason), "remux_errors": func() []string {
			out := make([]string, 0, len(rec.RemuxErrors))
			for _, e := range rec.RemuxErrors {
				out = append(out, redactDiagnostics(e))
			}
			return out
		}(),
	}); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("sources.json", recordSourceDiagnostics(*rec)); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("passport.json", a.recordingPassport(*rec)); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("jobs.json", jobRows); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("events.json", journal); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("README.json", map[string]any{
		"created_at": time.Now().UTC(),
		"warning":    "События отредактированы от известных URL и токенов. Проверьте файл перед передачей третьим лицам.",
		"limits":     fmt.Sprintf("%d событий, %d задач; старые события могли быть удалены ротацией журнала", len(journal.Events), len(jobRows)),
	}); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, errors.New("не удалось завершить ZIP диагностики")
	}
	return buf.Bytes(), nil
}
