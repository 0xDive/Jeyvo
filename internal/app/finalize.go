package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// finalizeRecording writes ONE finished output per broadcast. Capture chunks
// remain on disk until both the finished file and history update are durable.
func (m *Manager) finalizeRecording(rec *Record, settings Settings) {
	_ = m.finalizeRecordingContext(context.Background(), rec, settings)
}

// finalizeRecordingContext stops optional external GPU processing when the
// server shuts down. Cancelled jobs retain their original media chunks and
// stay resumable from the durable queue on the next launch.
func (m *Manager) finalizeRecordingContext(ctx context.Context, rec *Record, settings Settings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(rec.Files) == 0 {
		return nil
	}
	// An offline confirmation can arrive after a checkpointed network pause.
	// Close that final .part safely before treating it as an invalid source.
	if err := prepareCaptureForFinalization(ctx, rec); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.fallbackParts(rec, settings, fmt.Errorf("закрытие контрольной точки перед сборкой: %w", err))
		return nil
	}
	paths := make([]string, 0, len(rec.Files))
	totalDuration := 0.0
	allTS, allFMP4 := true, true
	for _, part := range rec.Files {
		if strings.HasSuffix(part.Path, ".part") {
			m.fallbackParts(rec, settings, errors.New("неподтверждённая временная часть; исходник и журнал сохранены"))
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(part.Path), ".ts") {
			allTS = false
		}
		if !strings.HasSuffix(strings.ToLower(part.Path), ".mp4") {
			allFMP4 = false
		}
		paths = append(paths, part.Path)
		totalDuration += part.Duration
	}
	stem := rec.outputStem
	if stem == "" {
		stem = strings.TrimSuffix(paths[0], filepath.Ext(paths[0]))
	}
	output := settings.OutputContainer
	if output == "" {
		output = "mp4"
	}
	if output != "mp4" && output != "mov" && output != "ts" {
		m.fallbackParts(rec, settings, fmt.Errorf("неизвестный формат %q", output))
		return nil
	}
	if allFMP4 && output == "ts" {
		// A fragmented MP4 cannot be renamed into MPEG-TS.
		output = "mp4"
	}
	target := stem + "." + output
	if err := os.MkdirAll(filepath.Dir(target), 0750); err != nil {
		m.fallbackParts(rec, settings, err)
		return nil
	}
	var (
		size      int64
		err       error
		temporary string
	)
	gpuMode := settings.VideoMode != "" && settings.VideoMode != VideoCopy && output != "ts"
	didEncode := gpuMode
	joinParts := func() (int64, error) {
		if err := ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err != nil {
			return 0, err
		}
		didEncode = true
		if output == "mp4" && (len(paths) > 1 || allTS) && !settings.DisableJoinEncode && settings.VideoMode != VideoHEVC {
			return encodeJoinedMP4(ctx, paths, target, settings, m.hardware, func(stage string) {
				m.logEvent("info", "%s: %s", rec.Name, stage)
				if sink, ok := progressReporter(ctx); ok {
					sink.Report(Progress{Variant: "Сборка MP4", Stage: stage, UpdatedAt: time.Now().UTC()})
				}
			})
		}
		return mergePartsWithConfiguredGPUCached(ctx, paths, target, settings, m.hardware)
	}
	// EXTINF durations are independent of MPEG-TS PTS/DTS. Use them as a
	// safety bound for COPY only, so damaged producer clocks cannot grow a
	// many-hour, multi-gigabyte MP4 out of a shorter recording.
	copyCtx := withFFmpegTimelineGuard(ctx, totalDuration)
	// If a previous attempt already left a rejected multi-GB MP4, do not
	// build the same invalid native output once more. Try the independent
	// FFmpeg copy muxer directly against the retained original parts.
	priorRejected := ""
	if !gpuMode && output != "ts" && (allTS || allFMP4) {
		priorRejected, err = firstRejectedOutput(target)
		if err != nil {
			m.fallbackParts(rec, settings, err)
			return nil
		}
	}
	switch {
	case priorRejected != "":
		m.logEvent("info", "%s: предыдущий непроверенный MP4 сохранён; пробуем независимый FFmpeg copy", rec.Name)
		if err = ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err == nil {
			size, err = remuxWithFFmpegCopy(copyCtx, paths, target, output)
		}
	case allTS && output == "ts":
		if err = ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err == nil {
			size, err = postprocess.Concatenate(ctx, paths, target)
		}
	case allTS && !gpuMode:
		// Prefer FFmpeg's standard MP4 muxer for QuickTime compatibility.
		// It copies H.264/AAC without transcoding. Native mux is an alternate
		// implementation and must independently pass the full decode gate.
		if err = ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err == nil {
			size, err = remuxWithFFmpegCopy(copyCtx, paths, target, output)
		}
	case allTS && gpuMode:
		// Even when GPU encoding is requested, create the intermediate
		// with the same standards-based FFmpeg copy path as regular MP4s.
		// If copy is unsafe, transcode the original parts independently.
		temporary = filepath.Join(filepath.Dir(paths[0]), "source-joined.mp4")
		if err = ensureRemuxFreeSpace(paths, temporary, settings.MinFreeGB); err == nil {
			_, err = remuxWithFFmpegCopy(copyCtx, paths, temporary, "mp4")
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
			gpuSettings := settings
			gpuSettings.OutputContainer = output
			size, _, err = transcodeGPUCached(ctx, temporary, target, gpuSettings, m.hardware)
			cancel()
		} else if errors.Is(err, errJoinNeedsEncoding) {
			size, err = joinParts()
		}
	case allFMP4 && !gpuMode:
		if err = ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err == nil {
			size, err = remuxWithFFmpegCopy(copyCtx, paths, target, output)
		}
	case allFMP4 && gpuMode:
		temporary = filepath.Join(filepath.Dir(paths[0]), "source-joined.mp4")
		if err = ensureRemuxFreeSpace(paths, temporary, settings.MinFreeGB); err == nil {
			_, err = remuxWithFFmpegCopy(copyCtx, paths, temporary, "mp4")
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
			gpuSettings := settings
			gpuSettings.OutputContainer = output
			size, _, err = transcodeGPUCached(ctx, temporary, target, gpuSettings, m.hardware)
			cancel()
		} else if errors.Is(err, errJoinNeedsEncoding) {
			size, err = joinParts()
		}
	case gpuMode:
		// Mixed TS/fMP4 sessions can occur when Twitch switches stream
		// delivery format. They cannot be byte-concatenated, but can be
		// merged as separately decoded inputs with explicit GPU processing.
		size, err = joinParts()

	case output == "mp4" && len(paths) > 1:
		if err = ensureRemuxFreeSpace(paths, target, settings.MinFreeGB); err == nil {
			err = fmt.Errorf("%w: TS и fMP4", errJoinNeedsEncoding)
		}
	default:
		err = errors.New("нельзя объединить TS и fMP4 в один файл без перекодирования")
	}
	if !gpuMode && output == "mp4" && !settings.DisableJoinEncode && errors.Is(err, errJoinNeedsEncoding) && ctx.Err() == nil {
		size, err = joinParts()
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errFFmpegTimelineExceeded) {
			m.logDiagnostic("warning", "processing", rec.ChannelID, rec.ID, "invalid_media_timestamps", "%s: FFmpeg остановлен из-за невозможной длительности: %s", rec.Name, shortError(err))
		}
		// Do not leave a transient remuxed file in the working folder when
		// falling back to recoverable parts. Only the original parts matter.
		if temporary != "" {
			_ = os.Remove(temporary)
		}
		m.fallbackParts(rec, settings, fmt.Errorf("объединение частей: %w", err))
		return nil
	}
	// A syntactically completed remux is not proof of a playable file. Verify
	// BEFORE changing history or deleting recovery chunks. FFprobe validates
	// the media tracks when installed; the native box check always runs.
	verifyFinished := func() (mediaverify.Result, error) {
		result, err := mediaverify.Verify(ctx, target, totalDuration)
		if err != nil {
			return result, err
		}
		// FFprobe parses metadata but cannot show that the browser can seek.
		// Require actual decoded frames at independent MP4 seek points BEFORE
		// deleting irreplaceable HLS chunks. Cleanup still requires a full decode.
		if result.Status != "verified" {
			return result, errors.New("проверка перемотки невозможна без FFprobe; исходные части должны остаться")
		}
		checks, err := mediaverify.VerifySeek(ctx, target, result.DurationSeconds)
		if err != nil {
			return result, err
		}
		if !gpuMode && output != "ts" {
			if durationErr := mediaverify.VerifyAssembledDuration(ctx, paths, result.DurationSeconds); durationErr != nil {
				return result, durationErr
			}
		}
		// Metadata and sample seeks can pass even when H.264 reference frames
		// are damaged; decode all frames before the history/cleanup commit.
		before, statErr := os.Lstat(target)
		if statErr != nil || !before.Mode().IsRegular() {
			return result, errors.New("проверяемый файл недоступен или не является обычным файлом")
		}
		result.SeekChecks = checks
		deep := needsFullDecode(settings.VerifyMode, *rec, didEncode, result)
		var deepErr error
		if deep {
			if sink, ok := progressReporter(ctx); ok {
				publish := func(seconds float64) {
					p := Progress{Variant: "Контроль качества", Stage: "Полное декодирование кадров", Seconds: seconds, DurationSeconds: result.DurationSeconds, UpdatedAt: time.Now().UTC()}
					if result.DurationSeconds > 0 {
						p.Percent = 100 * seconds / result.DurationSeconds
						if p.Percent > 99.9 {
							p.Percent = 99.9
						}
					}
					sink.Report(p)
				}
				publish(0)
				deepErr = mediaverify.VerifyDeepWithProgress(ctx, target, publish)
			} else {
				deepErr = mediaverify.VerifyDeep(ctx, target)
			}
		}
		if deepErr != nil {
			return result, fmt.Errorf("полное декодирование перед публикацией: %w", deepErr)
		}
		if output != "ts" {
			if err := mediaverify.VerifyAppleCodecEnvelope(ctx, target); err != nil {
				return result, fmt.Errorf("проверка профиля MP4 для QuickTime: %w", err)
			}
		}
		after, statErr := os.Lstat(target)
		if statErr != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return result, errors.New("файл изменился во время декодирования; исходники сохранены")
		}
		result.CheckedAt = time.Now().UTC()
		result.DeepVerified = deep
		if !deep {
			result.Warning = fmt.Sprintf("FFprobe и %d контрольные перемотки пройдены. Исходники сохранены", checks)
			return result, nil
		}
		result.Warning = fmt.Sprintf("Полная проверка декодирования FFmpeg пройдена; FFprobe и %d контрольные перемотки пройдены", checks)
		return result, nil
	}
	verification, verifyErr := verifyFinished()
	if verifyErr != nil {
		// The native mux can succeed syntactically but produce an MP4 which
		// FFprobe cannot read on real-world broadcasts. Keep that output for
		// investigation and attempt a SECOND, lossless muxer from the original
		// chunks. Never perform implicit CPU/GPU transcoding here.
		suspect, repeated, moveErr := quarantineUnverifiedOnce(target, paths)
		if moveErr != nil {
			m.logEvent("warning", "Не удалось сохранить подозрительный файл %s: %v", target, moveErr)
		} else {
			if repeated {
				m.logEvent("warning", "%s: повторный непроверенный MP4 удалён, первый сохранён: %s", rec.Name, filepath.Base(suspect))
			} else {
				m.logEvent("warning", "%s: результат сборки не прошёл проверку (%s); сохранён %s", rec.Name, shortError(verifyErr), filepath.Base(suspect))
			}
			// A second muxer would not establish QuickTime compatibility.
			// Quarantine suspect output and preserve the actual HLS chunks.

		}
	}
	if verifyErr != nil {
		m.logDiagnostic("warning", "processing", rec.ChannelID, rec.ID, "media_seek_or_probe_failed", "%s: итоговое видео не прошло проверку: %s", rec.Name, shortError(verifyErr))
		// A failed FFmpeg copy may say only "exit status 1" on Windows.
		// Report which saved parts FFprobe can read and where codecs drift.
		m.logEvent("warning", "%s: диагностика частей после сбоя: %s", rec.Name, diagnoseCaptureParts(ctx, paths))
		m.fallbackParts(rec, settings, fmt.Errorf("проверка итогового видео: %w", verifyErr))
		return nil
	}
	rec.Verification = verification
	m.logDiagnostic("info", "processing", rec.ChannelID, rec.ID, "media_seek_verified", "%s: %s", rec.Name, verification.Warning)
	// A shutdown must not report a successful finalization, but leave the
	// completed target for non-destructive reconciliation on next startup.
	if err := ctx.Err(); err != nil {
		return err
	}
	// Before touching the chunks, save the new path to history.
	originalFiles, originalBytes := rec.Files, rec.Bytes
	rec.Files = []Part{{Path: target, Bytes: size, Duration: totalDuration}}
	rec.Bytes = size
	rec.DurationSeconds = totalDuration
	if err := m.store.updateRecord(*rec); err != nil {
		rec.Files, rec.Bytes = originalFiles, originalBytes
		m.logEvent("error", "%s: готовый файл есть, но историю обновить не удалось: %v; части сохранены", rec.Name, err)
		rec.RemuxErrors = append(rec.RemuxErrors, "не удалось сохранить итоговый путь в истории")
		return nil
	}
	m.logEvent("info", "%s: готов один файл %s (%s), исходных частей %d", rec.Name, filepath.Base(target), humanBytes(size), len(paths))
	// A clean FFmpeg software decode cannot prove Apple's hardware decoder
	// will accept a 4+ hour MP4. Preserve originals for all finished MP4/MOV
	// until the user explicitly approves the existing two-step source cleanup.
	// A capture made before this policy can still be recovered from retained
	// original segments. Never delete source frames merely for passing FFprobe.
	preserveParts := len(rec.SourceFiles) > 0 || settings.KeepSourceTS || rec.MissingSegments > 0 || rec.CaptureEndState == "incomplete" || output == "mp4" || output == "mov"
	if !settings.KeepSourceTS && (output == "mp4" || output == "mov") {
		m.logEvent("info", "%s: исходные HLS-части сохранены до ручной проверки MP4 на целевом устройстве и явного подтверждения очистки", rec.Name)
	}
	if preserveParts {
		archived := postprocess.ArchiveSources(paths, stem, m.logEvent)
		for i, source := range archived {
			part := originalFiles[i]
			part.Path = source
			alreadySaved := false
			for _, old := range rec.SourceFiles {
				if sameFilePath(old.Path, source) {
					alreadySaved = true
					break
				}
			}
			if !alreadySaved {
				rec.SourceFiles = append(rec.SourceFiles, part)
			}
		}
		if err := m.store.updateRecord(*rec); err != nil {
			m.logEvent("warning", "Исходники сохранены, но пути не записались в историю: %v", err)
		}
	} else {
		for _, path := range paths {
			if err := os.Remove(path); err != nil {
				m.logEvent("warning", "не удалось удалить временный фрагмент %s: %v", path, err)
			}
		}
	}
	// With independent HLS audio/video renditions the muxed part is only
	// one of three files. Drop the original tracks after a validated MP4 or
	// expose them when the user enabled source retention. Never do this
	// earlier: unsuccessful remuxes must retain both tracks for recovery.
	m.settleCaptureSources(rec, stem, preserveParts)
	if temporary != "" && (!settings.KeepSourceTS || !allTS) {
		if err := os.Remove(temporary); err != nil && !os.IsNotExist(err) {
			m.logEvent("warning", "не удалось удалить временный объединённый файл %s: %v", temporary, err)
		}
	}
	cleanupRecoveryCheckpoints(stem)
	// Remove hidden working folders only when they are empty.
	for _, path := range paths {
		folder := filepath.Dir(path)
		_ = os.Remove(folder)
		if filepath.Base(filepath.Dir(folder)) == ".jeyvo" {
			_ = os.Remove(filepath.Dir(folder))
		}
	}
	return nil
}

// Keep the existing app call sites until path identity checks are migrated
// alongside their owning domain.
func sameFilePath(a, b string) bool { return postprocess.SameFilePath(a, b) }

// If a format change or merging is impossible, never discard chunks and
// never pretend the session became one video. Publish hard links under a
// visible " - parts" folder and make the paths durable before cleaning work
// files. Hard links do not duplicate terabytes of video data.
func (m *Manager) fallbackParts(rec *Record, _ Settings, issue error) {
	rec.RemuxErrors = append(rec.RemuxErrors, issue.Error())
	m.logEvent("warning", "%s: один видеофайл не получился: %s; части сохранены", rec.Name, shortError(issue))
	if len(rec.Files) == 0 {
		return
	}
	stem := rec.outputStem
	if stem == "" {
		stem = filepath.Join(filepath.Dir(rec.Files[0].Path), "восстановленная запись")
	}
	previous := append([]Part(nil), rec.Files...)
	sources := make([]string, len(previous))
	for i, part := range previous {
		sources[i] = part.Path
	}
	publication, err := postprocess.StageRecovery(stem, sources, m.logEvent)
	if err != nil {
		m.logEvent("warning", "Не удалось открыть папку частей %s: %v", stem+" - parts", err)
		return
	}
	for i := range rec.Files {
		rec.Files[i].Path = publication.Paths[i]
	}
	// No original is removed before the new paths are durably recorded.
	if err := m.store.updateRecord(*rec); err != nil {
		m.logEvent("error", "Не удалось обновить пути восстановленных частей: %v", err)
		rec.Files = previous
		publication.Rollback()
		return
	}
	publication.Commit(m.logEvent)
	if publication.Complete {
		m.logEvent("warning", "Исходные части записи доступны в папке %s", stem+" - parts")
	} else {
		m.logEvent("warning", "Часть исходных фрагментов не удалось переместить в %s; их прежние пути сохранены в истории", stem+" - parts")
	}
}

func needsFullDecode(mode string, rec Record, encoded bool, result mediaverify.Result) bool {
	if mode == "fast" {
		return false
	}
	if mode != "smart" {
		return true
	}
	return encoded || len(rec.Files) != 1 || rec.MissingSegments > 0 || rec.Reconnects > 0 || rec.SegmentRetries > 0 || rec.CaptureEndState == "incomplete" || rec.AdsFiltered > 0 || result.VideoSeconds == 0 || result.AudioSeconds == 0 || result.VideoSeconds-result.AudioSeconds > 1 || result.AudioSeconds-result.VideoSeconds > 1
}
