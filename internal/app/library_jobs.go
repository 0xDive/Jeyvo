package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func uniqueMediaJobID(prefix string) (string, error) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(nonce[:]), nil
}
func (a *API) queueVerification(id, mode string) error {
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	if mode != "fast" && mode != "full" {
		return errors.New("Проверка: выберите fast или full")
	}
	if a.manager.queue == nil {
		return errors.New("Очередь недоступна")
	}
	file, err := a.recordingFile(id)
	if err != nil {
		return errors.New("Нет одного завершённого видеофайла для проверки")
	}
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() {
		return errors.New("Видеофайл отсутствует или недоступен. Проверьте диск и папку записи")
	}
	for _, j := range a.manager.queue.List() {
		if j.RecordID == id && (j.Kind == jobs.Verify || j.Kind == jobs.Repair || j.Kind == jobs.Finalize || j.Kind == jobs.PrepareSources || j.Kind == jobs.Transcode) && (j.State == jobs.Pending || j.State == jobs.Paused || j.State == jobs.Running || j.State == jobs.Cancelling) {
			return errors.New("Для записи уже выполняется проверка или восстановление")
		}
	}
	taskID, err := uniqueMediaJobID("verify")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"mode": mode})
	_, err = a.manager.queue.Enqueue(jobs.Job{ID: taskID, Kind: jobs.Verify, RecordID: id, Body: string(body)})
	return err
}
func (a *API) queueRecovery(id, encoder string, extra ...encodeOptions) error {
	return a.queueRepair(id, encoder, "", extra...)
}
func (a *API) queueRepair(id, encoder, vod string, extra ...encodeOptions) error {
	options := encodeOptions{Profile: EncodeBalanced}
	if len(extra) > 0 {
		options = extra[0]
	}
	if !validEncodeProfile(options.Profile) {
		return errors.New("Профиль: fast, balanced или quality")
	}
	options.Profile = normalizedEncodeProfile(options.Profile)
	allowed := map[string]bool{"auto": true, "copy": true, "mac_h264": true, "mac_copy": true, "h264_nvenc": true, "hevc_nvenc": true, "h264_videotoolbox": true, "hevc_videotoolbox": true, "libx264": true}
	if !allowed[encoder] {
		return errors.New("Неизвестный энкодер")
	}
	if a.manager.queue == nil {
		return errors.New("Очередь недоступна")
	}
	var rec Record
	found := false
	state := a.store.read()
	for _, r := range state.Recordings {
		if r.ID == id {
			rec = r
			found = true
			break
		}
	}
	if !found {
		return os.ErrNotExist
	}
	if rec.Status == "recording" || rec.Status == "finalizing" {
		return errors.New("Запись сейчас обрабатывается")
	}
	if len(rec.Files) == 0 {
		return errors.New("У записи нет исходных частей")
	}
	if vod != "" {
		if a.remote || !strings.EqualFold(rec.Platform, "twitch") || rec.ImportVODID != "" || rec.MissingSegments == 0 || encoder != "auto" {
			return errors.New("восстановление из VOD доступно локально для эфиров Twitch с пропусками")
		}
		if vod != "auto" {
			archive, err := twitchArchive(vod)
			if err != nil {
				return err
			}
			vod = archive.ID
		}
		if _, err := fillSources(rec, rootForRecord(rec, state.Settings)); err != nil {
			return err
		}
	}
	if encoder == "mac_h264" || encoder == "mac_copy" {
		if len(rec.Files) != 1 {
			return errors.New("Вариант для macOS можно создать только из одного готового MP4/MOV")
		}
		ext := strings.ToLower(filepath.Ext(rec.Files[0].Path))
		if ext != ".mp4" && ext != ".mov" {
			return errors.New("Вариант для macOS можно создать только из MP4/MOV")
		}
	}
	if len(rec.Files) == 1 {
		ext := strings.ToLower(filepath.Ext(rec.Files[0].Path))
		if ext != ".ts" && ext != ".mp4" && ext != ".mov" {
			return errors.New("Неподдерживаемый тип исходного файла")
		}
		if ext != ".ts" && !singleMP4RepairEncoder(encoder) {
			return errors.New("Для одного MP4 доступны copy, H.264 NVENC, H.264 VideoToolbox и ручной CPU-режим")
		}
	}
	root, err := filepath.Abs(rootForRecord(rec, state.Settings))
	if err != nil {
		return err
	}
	for _, file := range rec.Files {
		if _, err := validateDeletePath(file.Path, root); err != nil {
			return fmt.Errorf("Недоступный исходный файл: %w", err)
		}
	}
	for _, j := range a.manager.queue.List() {
		if j.RecordID == id && (j.Kind == jobs.Repair || j.Kind == jobs.Finalize || j.Kind == jobs.PrepareSources || j.Kind == jobs.Verify || j.Kind == jobs.Transcode) && (j.State == jobs.Pending || j.State == jobs.Paused || j.State == jobs.Running || j.State == jobs.Cancelling) {
			return errors.New("Обработка уже выполняется")
		}
	}
	taskID, err := uniqueMediaJobID("repair")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"vod": vod, "encoder": encoder, "profile": options.Profile, "hardware_decode": options.HardwareDecode})
	_, err = a.manager.queue.Enqueue(jobs.Job{ID: taskID, Kind: jobs.Repair, RecordID: id, Body: string(body)})
	return err
}
func (m *Manager) verifyRecording(ctx context.Context, job jobs.Job) error {
	var data struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(job.Body), &data); err != nil {
		return err
	}
	if data.Mode != "fast" && data.Mode != "full" {
		return errors.New("неверная проверка")
	}
	var rec Record
	found := false
	for _, r := range m.store.read().Recordings {
		if r.ID == job.RecordID {
			rec = r
			found = true
			break
		}
	}
	if !found || len(rec.Files) != 1 || rec.Status == "recording" || rec.Status == "finalizing" {
		return os.ErrNotExist
	}
	// A verification is a real queue job too. Report its stage before FFprobe
	// starts, then use actual decoded timestamps, never a fabricated timer.
	m.setJobProgress(job.ID, Progress{Stage: "Проверка контейнера и FFprobe", Variant: "Проверка видео", UpdatedAt: time.Now().UTC()})
	defer m.clearJobProgress(job.ID)
	result, err := mediaverify.Verify(ctx, rec.Files[0].Path, rec.DurationSeconds)
	if err == nil && data.Mode == "full" {
		started := time.Now()
		m.setJobProgress(job.ID, Progress{Stage: "Декодирование всех кадров", Variant: "Полная проверка", UpdatedAt: started.UTC()})
		err = mediaverify.VerifyDeepWithProgress(ctx, rec.Files[0].Path, func(seconds float64) {
			progress := Progress{Stage: "Декодирование всех кадров", Variant: "Полная проверка", Seconds: seconds, UpdatedAt: time.Now().UTC(), DurationSeconds: result.DurationSeconds, Mode: "decode"}
			if progress.DurationSeconds > 0 {
				progress.Percent = math.Min(99.9, math.Max(0, seconds/progress.DurationSeconds*100))
			}
			elapsed := time.Since(started).Seconds()
			if elapsed > 0.5 && seconds > 0 {
				progress.Speed = fmt.Sprintf("%.2fx", seconds/elapsed)
			}
			m.setJobProgress(job.ID, progress)
		})
		if err == nil {
			result.DeepVerified = true
			result.Warning = "Полная проверка декодирования FFmpeg пройдена"
		}
	} else if err == nil && data.Mode == "fast" && result.Status == "verified" {
		m.setJobProgress(job.ID, Progress{Stage: "Контрольные перемотки", Variant: "Быстрая проверка", UpdatedAt: time.Now().UTC()})
		var checked int
		checked, err = mediaverify.VerifySeek(ctx, rec.Files[0].Path, result.DurationSeconds)
		if err == nil {
			result.SeekChecks = checked
			result.Warning = fmt.Sprintf("FFprobe и %d контрольные перемотки пройдены; полное декодирование не проводилось", checked)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		result.Status = "failed"
		result.Warning = err.Error()
		result.CheckedAt = time.Now().UTC()
	}
	// Preserve capture completeness; media verification never upgrades an
	// incomplete broadcast to a complete one.
	rec.Verification = result
	if e := m.store.updateRecord(rec); e != nil {
		return e
	}
	if err != nil {
		m.logDiagnostic("error", "processing", rec.ChannelID, rec.ID, "media_verification_failed", "%s: проверка видео не пройдена: %s", rec.Name, shortError(err))
	} else if result.Status != "verified" {
		m.logDiagnostic("warning", "processing", rec.ChannelID, rec.ID, "media_verification_incomplete", "%s: проверены только метаданные; FFprobe или FFmpeg отсутствует", rec.Name)
	} else {
		m.logDiagnostic("info", "processing", rec.ChannelID, rec.ID, "media_verification_passed", "%s: проверка видео (%s) пройдена", rec.Name, data.Mode)
	}
	return err
}
func (m *Manager) repairRecord(ctx context.Context, job jobs.Job) error {
	var opts struct {
		VOD            string `json:"vod"`
		Encoder        string `json:"encoder"`
		Profile        string `json:"profile"`
		HardwareDecode bool   `json:"hardware_decode"`
	}
	if err := json.Unmarshal([]byte(job.Body), &opts); err != nil {
		return err
	}
	if !validEncodeProfile(opts.Profile) {
		return errors.New("неверный профиль кодирования")
	}
	ctx = withEncodeOptions(ctx, encodeOptions{Profile: opts.Profile, HardwareDecode: opts.HardwareDecode})
	state := m.store.read()
	var rec Record
	found := false
	for _, r := range state.Recordings {
		if r.ID == job.RecordID {
			rec = r
			found = true
			break
		}
	}
	if !found {
		return os.ErrNotExist
	}
	ctx = withFFmpegProgress(ctx, rec.DurationSeconds, func(progress Progress) {
		progress.Variant = "Исправление записи"
		m.setJobProgress(job.ID, progress)
	})
	m.setJobProgress(job.ID, Progress{Stage: "Подготовка исходных частей", Variant: "Восстановление записи", UpdatedAt: time.Now().UTC()})
	defer m.clearJobProgress(job.ID)
	if rec.Status == "recording" || rec.Status == "finalizing" {
		return errors.New("запись занята")
	}
	if len(rec.Files) == 0 {
		return errors.New("нет исходных файлов")
	}
	root, err := filepath.Abs(rootForRecord(rec, state.Settings))
	if err != nil {
		return err
	}
	if opts.VOD != "" {
		return m.fillFromVOD(ctx, job, rec, state.Settings, opts.VOD)
	}
	var paths []string
	allTS, allMP4 := true, true
	for _, file := range rec.Files {
		path, e := validateDeletePath(file.Path, root)
		if e != nil {
			return e
		}
		paths = append(paths, path)
		allTS = allTS && strings.EqualFold(filepath.Ext(path), ".ts")
		allMP4 = allMP4 && strings.EqualFold(filepath.Ext(path), ".mp4")
	}
	if len(paths) == 1 && (strings.EqualFold(filepath.Ext(paths[0]), ".mp4") || strings.EqualFold(filepath.Ext(paths[0]), ".mov")) {
		return m.repairFinishedMP4(ctx, rec, paths[0], root, opts.Encoder, state.Settings.MinFreeGB)
	}
	if !allTS && !allMP4 {
		return errors.New("неподдерживаемое сочетание частей")
	}
	stem := rec.OutputStem
	if stem == "" {
		stem = inferStemFromPart(paths[0])
	}
	dest := stem + ".mp4"
	if len(paths) == 1 && filepath.Clean(paths[0]) == filepath.Clean(dest) {
		return errors.New("целевой MP4 уже существует")
	}
	if _, e := os.Lstat(dest); e == nil {
		// A previous failed finalization can leave a broken MP4 at the
		// expected path. Never overwrite it during a user-initiated rebuild.
		// Publish the verified reconstruction as a separate file instead.
		dest = stem + " - rebuilt.mp4"
		if _, e = os.Lstat(dest); e == nil {
			return errors.New("Предыдущий MP4 и файл пересборки существуют; перезапись запрещена")
		} else if !os.IsNotExist(e) {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0750); err != nil {
		return err
	}
	// An eight-hour capture may require another ~30 GiB. Check storage
	// before touching output, never half-fill a disk holding live captures.
	if err = ensureRemuxFreeSpace(paths, dest, state.Settings.MinFreeGB); err != nil {
		return err
	}
	var size int64
	if allTS {
		size, _, err = recoverSavedTS(ctx, paths, dest, "mp4", opts.Encoder)
	} else if allMP4 {
		// Use the same non-destructive verified recovery path as the CLI.
		// Do not re-create rejected native MP4s on every queued retry.
		size, _, err = recoverSavedMP4(ctx, paths, dest, opts.Encoder)
	} else {
		return errors.New("неподдерживаемые части")
	}
	if err != nil {
		return err
	}
	result, err := mediaverify.Verify(ctx, dest, rec.DurationSeconds)
	if err != nil {
		return fmt.Errorf("MP4 создан, но проверка не прошла; файл и исходные части сохранены: %w", err)
	}
	if result.Status != "verified" {
		return errors.New("для подтверждения восстановления нужен FFprobe")
	}
	if err = mediaverify.VerifyDeep(ctx, dest); err != nil {
		_, _, _ = quarantineUnverifiedOnce(dest, paths)
		return fmt.Errorf("восстановленный MP4 не прошёл декодирование: %w", err)
	}
	result.DeepVerified = true
	result.Warning = "Полная проверка декодирования FFmpeg пройдена"
	rec.SourceFiles = mergeSourceProvenance(rec.SourceFiles, rec.Files)
	rec.Files = []Part{{Path: dest, Bytes: size, Duration: result.DurationSeconds}}
	rec.Bytes = size
	rec.Verification = result
	rec.RecoveryPartial = false
	rec.RemuxErrors = nil
	rec.OutputStem = stem
	// A recovered file is not evidence that every HLS segment was captured.
	if rec.MissingSegments == 0 && rec.CaptureEndState == "done" {
		rec.Status = "done"
	} else {
		rec.Status = "incomplete"
	}
	rec.Reason = "Восстановлено из сохранённых частей; оригиналы сохранены"
	if err = m.store.updateRecord(rec); err != nil {
		return fmt.Errorf("MP4 готов, но история не сохранена; исходники сохранены: %w", err)
	}
	m.logEvent("info", "Восстановлена запись %s (%s)", rec.Name, humanBytes(size))
	return nil
}
