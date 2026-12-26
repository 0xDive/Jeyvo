package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ff "github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// archivedRepairParts returns only explicitly numbered and accessible TS/MP4
// segments belonging to this recording. Ignore a missing archive, but report
// invalid archives so the UI cannot promise that an incomplete set was used.
func archivedRepairParts(rec Record, original, root string) ([]string, error) {
	stem := strings.TrimSuffix(original, filepath.Ext(original))
	for _, folder := range []string{stem + " - sources", stem + " - parts"} {
		if _, err := os.Lstat(folder); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("каталог исходников недоступен: %s", filepath.Base(folder))
		}
		paths, err := postprocess.FindArchivedParts(folder)
		if err != nil {
			return nil, fmt.Errorf("архив исходных частей %s найден, но не пригоден для безопасной сборки: %w", filepath.Base(folder), err)
		}
		for _, path := range paths {
			if _, err := validateDeletePath(path, root); err != nil {
				return nil, fmt.Errorf("небезопасная исходная часть: %w", err)
			}
		}
		return paths, nil
	}
	if len(rec.SourceFiles) >= 2 || (len(rec.SourceFiles) == 1 && strings.EqualFold(filepath.Ext(rec.SourceFiles[0].Path), ".ts")) {
		paths := make([]string, 0, len(rec.SourceFiles))
		allTS, allMP4 := true, true
		for _, source := range rec.SourceFiles {
			extension := strings.ToLower(filepath.Ext(source.Path))
			allTS = allTS && extension == ".ts"
			allMP4 = allMP4 && extension == ".mp4"
			paths = append(paths, source.Path)
		}
		if allTS || allMP4 {
			for _, path := range paths {
				if _, err := validateDeletePath(path, root); err != nil {
					return nil, fmt.Errorf("сохранённая исходная часть недоступна: %w", err)
				}
			}
			return paths, nil
		}
	}
	return nil, nil
}

// repairFinishedMP4 never mutates the original (even on FFmpeg failure). It
// prefers saved capture segments, if available, over the already damaged MP4.
// Only a complete reconstruction may clear timeline errors. Explicit H.264
// salvage can keep a shorter playable result, labelled INCOMPLETE.
func (m *Manager) repairFinishedMP4(ctx context.Context, rec Record, original, root, encoder string, minimumFreeGB int) error {
	if !singleMP4RepairEncoder(encoder) {
		return errors.New("для исправления одного MP4 выберите copy, H.264 CPU или доступный GPU H.264")
	}
	var (
		originals []string
		err       error
	)
	if encoder != "mac_h264" && encoder != "mac_copy" {
		originals, err = archivedRepairParts(rec, original, root)
		if err != nil {
			return err
		}
	}
	// A compatibility copy uses the selected MP4's timeline. Existing
	// archived TS/fMP4 remain untouched, even when archives are incomplete.
	dest := strings.TrimSuffix(original, filepath.Ext(original)) + " - repaired.mp4"
	if encoder == "mac_h264" {
		if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(original, filepath.Ext(original))), " - macos h264") {
			return errors.New("запись уже содержит macOS H.264; повторная перекодировка не нужна")
		}
		dest = strings.TrimSuffix(original, filepath.Ext(original)) + " - macOS H264.mp4"
	} else if encoder == "mac_copy" {
		if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(original, filepath.Ext(original))), " - quicktime-remux") {
			return errors.New("запись уже перепакована для QuickTime")
		}
		dest = strings.TrimSuffix(original, filepath.Ext(original)) + " - quicktime-remux.mp4"
	}
	if _, err := os.Lstat(dest); err == nil {
		return errors.New("файл восстановления уже существует; не перезаписываем его. Проверьте его перед повторной попыткой")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(originals) == 0 {
		originals = []string{original}
	}
	if err := ensureRemuxFreeSpace(originals, dest, minimumFreeGB); err != nil {
		return err
	}
	var (
		size    int64
		result  mediaverify.Result
		partial bool
	)
	if len(originals) > 1 || (len(originals) == 1 && !sameFilePath(originals[0], original)) {
		if strings.EqualFold(filepath.Ext(originals[0]), ".ts") {
			size, _, err = recoverSavedTS(ctx, originals, dest, "mp4", encoder)
		} else {
			size, _, err = recoverSavedMP4(ctx, originals, dest, encoder)
		}
		if err == nil {
			result, err = mediaverify.Verify(ctx, dest, rec.DurationSeconds)
			if err == nil && result.Status != "verified" {
				err = errors.New("для подтверждения исправления нужен FFprobe")
			}
			if err == nil {
				markRepairChecking(ctx)
				err = mediaverify.VerifyDeep(ctx, dest)
			}
			if err != nil {
				// The reconstruction was built from originals, which are
				// still present. Keep one rejected file for diagnosis, but
				// never advertise it as a finished video.
				if _, quarantineErr := quarantineUnverified(dest); quarantineErr != nil {
					return fmt.Errorf("проверка восстановленного видео: %v; не удалось изолировать файл: %w", err, quarantineErr)
				}
				return fmt.Errorf("проверка восстановленного видео из частей: %w; оригиналы сохранены", err)
			}
		}
	} else {
		requested := encoder
		if requested == "auto" {
			requested = "copy"
		}
		size, result, partial, err = remuxSingleMP4(ctx, original, dest, requested, rec.DurationSeconds)
		if encoder == "auto" && errors.Is(err, errJoinNeedsEncoding) && ctx.Err() == nil {
			copyErr := err
			size, err = tryJoinEncoders(ctx, repairSettings(ctx), probeVideoCapabilities(ctx), repairDecision(ctx), func(runCtx context.Context, mode string) (int64, error) {
				n, vr, part, e := remuxSingleMP4(runCtx, original, dest, mode, rec.DurationSeconds)
				result, partial = vr, part
				return n, e
			})
			if err != nil {
				err = errors.Join(copyErr, err)
			}
		}
	}
	if err != nil {
		return err
	}
	// Before changing history, preserve pointers to ALL originals so a user
	// can play or examine them, and later deletion remains explicit.
	sources := append([]Part(nil), rec.SourceFiles...)
	for _, path := range append([]string{original}, originals...) {
		exists := false
		for _, source := range sources {
			if sameFilePath(source.Path, path) {
				exists = true
				break
			}
		}
		if !exists {
			info, statErr := os.Stat(path)
			if statErr != nil {
				return fmt.Errorf("результат сохранён в %s, но исходник недоступен: %w", dest, statErr)
			}
			sources = append(sources, Part{Path: path, Bytes: info.Size()})
		}
	}
	rec.SourceFiles = sources
	rec.Files = []Part{{Path: dest, Bytes: size, Duration: result.DurationSeconds}}
	rec.Bytes = size
	result.DeepVerified = true
	rec.Verification = result
	rec.RecoveryPartial = partial
	if encoder == "mac_h264" {
		rec.Reason = "Создан отдельный H.264/AAC MP4 для macOS; оригинал сохранён"
		rec.Verification.Warning = "FFmpeg полностью декодировал новый H.264/AAC; профиль MP4 проверен. QuickTime/VideoToolbox на Mac не тестировался"
	} else if encoder == "mac_copy" {
		rec.Reason = "MP4 перепакован для QuickTime без перекодирования; оригинал сохранён"
		rec.Verification.Warning = "Проверка декодирования FFmpeg пройдена; профиль MP4 проверен. QuickTime/VideoToolbox на Mac не тестировался"
	} else if partial {
		rec.Status = "incomplete"
		rec.Reason = fmt.Sprintf("Частичное спасение MP4: доступно %s из %s захваченного видео. Исходный файл сохранён", formatRepairTime(result.DurationSeconds), formatRepairTime(rec.DurationSeconds))
		rec.Verification.Warning = "Спасены доступные кадры с перекодированием H.264; полное декодирование результата пройдено. Оригинал сохранён; потерянные кадры не восстановлены"
	} else {
		rec.Verification.Warning = "Полная проверка декодирования FFmpeg пройдена; исходный файл сохранён"
		rec.Reason = "Повторная сборка MP4 завершена; оригиналы сохранены"
	}
	if err := m.store.updateRecord(rec); err != nil {
		return fmt.Errorf("исправленное видео сохранено в %s, но история не обновлена: %w", dest, err)
	}
	m.logEvent("info", "Исправление записи %s завершено: %s (оригиналы сохранены)", rec.Name, dest)
	return nil
}

func formatRepairTime(seconds float64) string {
	if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return "00:00:00"
	}
	n := int64(seconds)
	return fmt.Sprintf("%02d:%02d:%02d", n/3600, (n/60)%60, n%60)
}

// videoInputRate gets the declared input frame rate before re-encoding. We
// refuse guessing, as invented 30/60 fps could silently corrupt hours of
// synchronization when rebuilding the timeline from frame/sample numbers.
func videoInputRate(ctx context.Context, filename string) (string, bool, error) {
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return "", false, err
	}
	binary := "ffprobe"
	if strings.EqualFold(filepath.Ext(ffmpeg), ".exe") {
		binary += ".exe"
	}
	probe := filepath.Join(filepath.Dir(ffmpeg), binary)
	if _, err = os.Stat(probe); err != nil {
		probe, err = exec.LookPath(binary)
		if err != nil {
			return "", false, errors.New("для определения частоты кадров нужен FFprobe")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := backgroundCommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type,r_frame_rate", "-of", "json", filename)
	out, err := cmd.Output()
	if err != nil {
		return "", false, fmt.Errorf("не удалось получить частоту кадров: %w", err)
	}
	var streams struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Rate      string `json:"r_frame_rate"`
		} `json:"streams"`
	}
	if err = json.Unmarshal(out, &streams); err != nil {
		return "", false, err
	}
	hasAudio := false
	for _, stream := range streams.Streams {
		if stream.CodecType == "audio" {
			hasAudio = true
		}
	}
	for _, stream := range streams.Streams {
		if stream.CodecType != "video" {
			continue
		}
		bits := strings.Split(stream.Rate, "/")
		if len(bits) != 2 {
			return "", false, errors.New("неизвестная частота кадров; безопасно нормализовать PTS нельзя")
		}
		n, ne := strconv.ParseInt(bits[0], 10, 32)
		d, de := strconv.ParseInt(bits[1], 10, 32)
		if ne != nil || de != nil || n <= 0 || d <= 0 || float64(n)/float64(d) < 1 || float64(n)/float64(d) > 120 {
			return "", false, errors.New("некорректная частота кадров; безопасно нормализовать PTS нельзя")
		}
		return fmt.Sprintf("%d/%d", n, d), hasAudio, nil
	}
	return "", false, errors.New("FFprobe не обнаружил видеодорожку")
}

// Only H.264 GPU encoders are supported for single-file timestamp salvage.
// A hardware encoder still needs software decoding and PTS normalization;
// it only accelerates encoding, never recreates missing frames.
func singleMP4RepairEncoder(name string) bool {
	switch name {
	case "auto", "copy", "mac_copy", "mac_h264", "libx264", "h264_nvenc", "h264_videotoolbox":
		return true
	default:
		return false
	}
}

// remuxSingleMP4 makes a second, separate file and fully decodes it before
// advertising success. "copy" does not re-encode, and cannot repair absent
// frames. "libx264" is opt-in lossy salvage that rebuilds PTS from decoded
// video-frame and audio-sample order, so a gap may shrink to a shorter clip.
func remuxSingleMP4(ctx context.Context, original, dest, encoder string, expected float64) (int64, mediaverify.Result, bool, error) {
	var empty mediaverify.Result
	if sameFilePath(original, dest) {
		return 0, empty, false, errors.New("оригинал и результат совпадают")
	}
	if _, err := os.Lstat(dest); err == nil {
		return 0, empty, false, errors.New("результат уже существует; перезапись запрещена")
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, empty, false, err
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return 0, empty, false, fmt.Errorf("для исправления MP4 нужен FFmpeg: %w", err)
	}
	originalStat, err := os.Stat(original)
	if err != nil || !originalStat.Mode().IsRegular() {
		return 0, empty, false, errors.New("исходный MP4 недоступен или изменён")
	}
	if !singleMP4RepairEncoder(encoder) {
		return 0, empty, false, errors.New("неизвестный режим восстановления одного MP4")
	}
	temp, err := os.CreateTemp(filepath.Dir(dest), ".jeyvo-repair-*.mp4")
	if err != nil {
		return 0, empty, false, err
	}
	tempPath := temp.Name()
	if err = temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return 0, empty, false, err
	}
	defer os.Remove(tempPath)
	ctx, cancel := context.WithTimeout(ctx, 18*time.Hour)
	defer cancel()
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "warning", "-progress", "pipe:1", "-nostats",
		"-fflags", "+genpts+discardcorrupt", "-err_detect", "ignore_err"}
	if encoder == "copy" || encoder == "mac_h264" || encoder == "mac_copy" {
		// In lossless or compatibility mode, fail on damaged inputs rather than encoding
		// concealed green reference frames into a seemingly valid new movie.
		args = []string{"-hide_banner", "-nostdin", "-loglevel", "warning", "-progress", "pipe:1", "-nostats", "-fflags", "+genpts", "-err_detect", "explode", "-xerror"}
	}
	if encoder != "copy" && encoder != "mac_h264" && encoder != "mac_copy" && encodingOptions(ctx).HardwareDecode {
		if encoder == "h264_nvenc" {
			args = append(args, "-hwaccel", "cuda")
		}
		if encoder == "h264_videotoolbox" {
			args = append(args, "-hwaccel", "videotoolbox")
		}
	}
	args = append(args, "-i", original, "-map", "0:v:0", "-map", "0:a:0?", "-sn", "-dn")
	if encoder == "copy" || encoder == "mac_copy" {
		args = append(args, "-c", "copy", "-avoid_negative_ts", "make_zero")
	} else if encoder == "mac_h264" {
		// This is not the damaged-timeline salvage mode. Keep the source's
		// presentation times (including variable-frame-rate sections) rather
		// than reconstructing PTS from frame number; preserve A/V sync.
		args = append(args, "-c:v", "libx264", "-preset", "medium", "-crf", "18", "-profile:v", "high",
			"-pix_fmt", "yuv420p", "-fps_mode:v:0", "passthrough", "-tag:v", "avc1",
			"-c:a", "aac", "-b:a", "192k", "-avoid_negative_ts", "make_zero")
	} else {
		rate, hasAudio, err := videoInputRate(ctx, original)
		if err != nil {
			return 0, empty, false, err
		}
		args = append(args, "-vf", "setpts=N/("+rate+"*TB)")
		if hasAudio {
			args = append(args, "-af", "asetpts=N/SR/TB")
		}
		opts := encodingOptions(ctx)
		quality, qualityErr := encoderQualityArgs(encoder, opts.Profile)
		if qualityErr != nil {
			return 0, empty, false, qualityErr
		}
		args = append(args, "-c:v", encoder)
		args = append(args, quality...)
		args = append(args, "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "192k", "-fps_mode:v:0", "passthrough")
	}
	args = append(args, "-movflags", "+faststart", "-f", "mp4", "-y", tempPath)
	cmd := backgroundCommandContext(ctx, ffmpeg, args...)
	cmd.WaitDelay = 5 * time.Second
	ffmpegOutput, err := runFFmpeg(ctx, cmd)
	if err != nil {
		if ctx.Err() != nil {
			return 0, empty, false, ctx.Err()
		}
		if errors.Is(err, ff.ErrDiskReserve) || strings.Contains(strings.ToLower(ffmpegOutput), "no space left") {
			return 0, empty, false, err
		}
		if encoder == "copy" && (fatalCopyMuxWarning(ffmpegOutput) != "" || strings.Contains(ffmpegOutput, "Invalid data found")) {
			err = errors.Join(err, errJoinNeedsEncoding)
		}
		if encoder == "h264_nvenc" || encoder == "h264_videotoolbox" {
			err = errors.Join(err, mediaprocess.ErrJoinEncoder)
		}
		excerpt := strings.Join(strings.Fields(ffmpegOutput), " ")
		if len(excerpt) > 600 {
			excerpt = excerpt[len(excerpt)-600:]
		}
		return 0, empty, false, fmt.Errorf("FFmpeg не смог пересобрать MP4 (%s): %w: %s; оригинал сохранён", encoder, err, excerpt)
	}
	if encoder == "mac_copy" || encoder == "mac_h264" {
		if warning := fatalCopyMuxWarning(ffmpegOutput); warning != "" {
			return 0, empty, false, fmt.Errorf("FFmpeg сообщает о нарушении временных меток или повреждении потока (%s); результат не опубликован", warning)
		}
		after, statErr := os.Stat(original)
		if statErr != nil || !os.SameFile(originalStat, after) || after.Size() != originalStat.Size() || !after.ModTime().Equal(originalStat.ModTime()) {
			return 0, empty, false, errors.New("исходный MP4 изменился во время обработки; результат не опубликован")
		}
	}
	if encoder == "copy" {
		if reason := fatalCopyMuxWarning(ffmpegOutput); reason != "" {
			return 0, empty, false, fmt.Errorf("%w: %s", errJoinNeedsEncoding, reason)
		}
	}
	stat, err := os.Stat(tempPath)
	if err != nil || stat.Size() < 1024 {
		return 0, empty, false, errors.New("FFmpeg не создал пригодный MP4; оригинал сохранён")
	}
	result, err := mediaverify.Verify(ctx, tempPath, 0)
	if err != nil || result.Status != "verified" {
		if err == nil {
			err = errors.New("нужен FFprobe для подтверждения результата")
		}
		return 0, empty, false, fmt.Errorf("проверка пересобранного MP4: %w; оригинал сохранён", err)
	}
	partial := false
	if encoder == "mac_h264" || encoder == "mac_copy" {
		// The entire point of this mode is faithful *compatibility* conversion.
		// Catch a hidden 10-minute PTS jump despite FFprobe/decode success.
		sourceProbe, e := mediaverify.Verify(ctx, original, 0)
		if e != nil || sourceProbe.Status != "verified" {
			return 0, empty, false, errors.New("исходный MP4 не проходит FFprobe; используйте восстановление повреждённой записи")
		}
		tolerance := math.Max(2.5, math.Min(15, sourceProbe.DurationSeconds*0.001))
		if math.Abs(result.DurationSeconds-sourceProbe.DurationSeconds) > tolerance {
			return 0, empty, false, fmt.Errorf("в новом MP4 длительность изменилась на %.1f сек; возможно нарушение PTS. Оригинал сохранён", result.DurationSeconds-sourceProbe.DurationSeconds)
		}
		report, e := mediaverify.InspectMacCompatibility(ctx, tempPath)
		if e != nil || report.Status != "parameters_ok" {
			return 0, empty, false, fmt.Errorf("новый MP4 не получил обычные параметры H.264/AAC/avc1 (статус %s): %v; оригинал сохранён. Попробуйте H.264 перекодирование", report.Status, e)
		}
		if e := mediaverify.VerifyAppleCodecEnvelope(ctx, tempPath); e != nil {
			return 0, empty, false, fmt.Errorf("QuickTime-контроль MP4: %w; оригинал сохранён", e)
		}
	}
	if expected > 0 {
		tolerance := mediaverify.DurationTolerance(expected)
		if result.DurationSeconds > expected+tolerance {
			return 0, empty, false, fmt.Errorf("%w: пересборка не исправила длительность: получено %s вместо захваченных %s; оригинал сохранён", errJoinNeedsEncoding, formatRepairTime(result.DurationSeconds), formatRepairTime(expected))
		}
		if result.DurationSeconds+tolerance < expected {
			if encoder == "copy" || encoder == "mac_copy" {
				return 0, empty, false, fmt.Errorf("%w: без перекодирования удалось получить лишь %s из %s. Для восстановления временной шкалы выберите H.264 NVENC / VideoToolbox при наличии GPU или явно CPU H.264; оригинал сохранён", errJoinNeedsEncoding, formatRepairTime(result.DurationSeconds), formatRepairTime(expected))
			}
			partial = true
		}
	}
	markRepairChecking(ctx)
	if err = mediaverify.VerifyDeep(ctx, tempPath); err != nil {
		return 0, empty, false, fmt.Errorf("восстановленный MP4 не прошёл полное декодирование: %w; оригинал сохранён", err)
	}
	if err = ctx.Err(); err != nil {
		return 0, empty, false, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return 0, empty, false, errors.New("пока работал FFmpeg, целевой файл уже появился; перезапись запрещена")
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, empty, false, err
	}
	// Link first: unlike Rename on Unix, it cannot overwrite a file that
	// appears after the collision check. Both paths are on one filesystem.
	if err = os.Link(tempPath, dest); err != nil {
		if renameErr := postprocess.PublishRepairRename(tempPath, dest); renameErr != nil {
			return 0, empty, false, fmt.Errorf("не удалось безопасно сохранить результат без замены файла (hardlink: %v): %w", err, renameErr)
		}
	}
	return stat.Size(), result, partial, nil
}

// The full decoder is a separate long phase. Do not keep a misleading 99.9%
// encoding progress bar on screen for the entire verification pass.
func markRepairChecking(ctx context.Context) {
	if sink, ok := progressReporter(ctx); ok {
		sink.Report(Progress{Variant: "Проверка кадров", UpdatedAt: time.Now().UTC()})
	}
}
