package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/media"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

var errJoinNeedsEncoding = errors.New("требуется перекодирование частей")

// remuxWithFFmpegCopy is a second, lossless muxing implementation for TS/fMP4
// sources when the native muxer emitted a file which FFprobe could not read.
// It NEVER re-encodes, overwrites an existing output, or removes source parts.
// The caller must verify the output before changing recording history.
func remuxWithFFmpegCopy(ctx context.Context, sources []string, target, container string) (int64, error) {
	if len(sources) == 0 || (container != "mp4" && container != "mov") {
		return 0, errors.New("для резервного объединения нужны части TS/MP4 и контейнер mp4/mov")
	}
	if _, err := os.Lstat(target); err == nil {
		return 0, errors.New("итоговый файл уже существует; перезапись запрещена")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	binary, err := locateFFmpeg()
	if err != nil {
		return 0, fmt.Errorf("резервное объединение требует установленного FFmpeg: %w", err)
	}
	// Fail closed before launching concat/copy: FFmpeg may produce a corrupt
	// midstream H.264 track even when it exits successfully.
	if sink, ok := progressReporter(ctx); ok {
		sink.Report(Progress{Variant: "Проверка копирования", Stage: "Сравнение кодеков и SPS/PPS", UpdatedAt: time.Now().UTC()})
	}
	var gaps media.TSGapScan
	if err := mediaverify.CheckCopyWithGaps(ctx, binary, sources, &gaps); err != nil {
		if len(sources) > 1 && errors.Is(err, mediaverify.ErrStreamMismatch) {
			return 0, fmt.Errorf("%w: %w", errJoinNeedsEncoding, err)
		}
		return 0, fmt.Errorf("проверка совместимости перед copy: %w", err)
	}
	var list bytes.Buffer
	list.WriteString("ffconcat version 1.0\n")
	for _, source := range sources {
		abs, err := filepath.Abs(source)
		if err != nil {
			return 0, err
		}
		if strings.ContainsAny(abs, "\r\n\x00") {
			return 0, errors.New("путь к части содержит недопустимый символ")
		}
		if filepath.Clean(abs) == filepath.Clean(target) {
			return 0, errors.New("исходник совпадает с результатом")
		}
		ext := strings.ToLower(filepath.Ext(abs))
		if ext != ".ts" && ext != ".mp4" {
			return 0, fmt.Errorf("неподдерживаемая часть %q", filepath.Base(abs))
		}
		st, err := os.Lstat(abs)
		if err != nil {
			return 0, err
		}
		if !st.Mode().IsRegular() || st.Size() < 1024 {
			return 0, fmt.Errorf("часть %s отсутствует или слишком мала", filepath.Base(abs))
		}
		quoted := strings.ReplaceAll(filepath.ToSlash(abs), "'", "'\\''")
		if len(gaps.Cuts) > 0 && container == "mp4" {
			// Give each continuous interval its own demuxer without duplicating
			// a multi-GB source. Concat rebases both tracks at the same cuts.
			var start int64
			for _, end := range append(gaps.Cuts, st.Size()) {
				fmt.Fprintf(&list, "file 'subfile,,start,%d,end,%d,,:file:%s'\n", start, end, quoted)
				start = end
			}
			continue
		}
		fmt.Fprintf(&list, "file '%s'\n", quoted)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0750); err != nil {
		return 0, err
	}
	manifest, err := os.CreateTemp(filepath.Dir(target), ".jeyvo-concat-*.txt")
	if err != nil {
		return 0, err
	}
	defer os.Remove(manifest.Name())
	if err := manifest.Chmod(0600); err != nil {
		_ = manifest.Close()
		return 0, err
	}
	if _, err := manifest.Write(list.Bytes()); err != nil {
		_ = manifest.Close()
		return 0, err
	}
	if err := manifest.Close(); err != nil {
		return 0, err
	}

	// A random intermediate output avoids clobbering previous crash artifacts.
	temp, err := os.CreateTemp(filepath.Dir(target), ".jeyvo-copy-*."+container)
	if err != nil {
		return 0, err
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer os.Remove(tempPath)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Hour)
	defer cancel()
	cmd := backgroundCommandContext(ctx, binary,
		"-hide_banner", "-nostdin", "-loglevel", "warning", "-progress", "pipe:1", "-nostats",
		"-fflags", "+genpts", "-protocol_whitelist", "file,subfile", "-f", "concat", "-safe", "0", "-i", manifest.Name(),
		"-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-sn", "-dn",
		"-copytb", "1", "-avoid_negative_ts", "make_zero",
		"-movflags", "+faststart", "-f", container, "-y", tempPath)
	cmd.WaitDelay = 5 * time.Second
	stderr, err := runFFmpeg(ctx, cmd)
	if err == nil {
		if reason := fatalCopyMuxWarning(stderr); reason != "" {
			err = ffmpeg.CopyWarningError(reason)
			if len(sources) > 1 {
				return 0, fmt.Errorf("%w: %w", errJoinNeedsEncoding, err)
			}
		}
	}
	if errors.Is(err, ffmpeg.ErrCorruptPacket) && (len(sources) > 1 || strings.EqualFold(filepath.Ext(sources[0]), ".ts")) {
		return 0, fmt.Errorf("%w: %w", errJoinNeedsEncoding, err)
	}
	if err != nil {
		stderr = strings.Join(strings.Fields(stderr), " ")
		runes := []rune(stderr)
		if len(runes) > 1400 {
			stderr = string(runes[len(runes)-1400:])
		}
		if stderr == "" {
			stderr = "FFmpeg не предоставил текст ошибки; проверьте исходные части через FFprobe и журнал процессов/диска"
		}
		return 0, fmt.Errorf("FFmpeg (без перекодирования): %w: %s", err, stderr)
	}
	st, err := os.Stat(tempPath)
	if err != nil || st.Size() < 1024 {
		return 0, errors.New("резервное объединение создало пустой файл")
	}
	// Never hand an unverified output to the recording history.
	verification, err := mediaverify.Verify(ctx, tempPath, 0)
	if err != nil {
		return 0, fmt.Errorf("FFmpeg создал непроверенный файл: %w", err)
	}
	if verification.Status != "verified" {
		return 0, errors.New("нельзя гарантировать корректную перемотку без FFprobe")
	}
	if _, err := mediaverify.VerifySeek(ctx, tempPath, verification.DurationSeconds); err != nil {
		return 0, fmt.Errorf("безопасность copy: итоговый MP4 не прошёл перемотку: %w", err)
	}
	if err := mediaverify.VerifyAssembledDuration(ctx, sources, verification.DurationSeconds); err != nil {
		return 0, fmt.Errorf("безопасность copy: %w", err)
	}
	if _, err := os.Lstat(target); err == nil {
		return 0, errors.New("пока работал FFmpeg, итоговый файл уже появился; замена запрещена")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	if err := os.Link(tempPath, target); err != nil {
		if renameErr := postprocess.PublishRepairRename(tempPath, target); renameErr != nil {
			return 0, fmt.Errorf("не удалось опубликовать copy без замены существующего файла (link: %v): %w", err, renameErr)
		}
	}
	return st.Size(), nil
}

// quarantineUnverified keeps broken outputs for investigation without silently
// replacing an earlier failed attempt. It never removes the source chunks.
func quarantineUnverified(target string) (string, error) {
	ext := filepath.Ext(target)
	stem := strings.TrimSuffix(target, ext)
	for i := 0; i < 1000; i++ {
		name := stem + ".unverified" + ext
		if i > 0 {
			name = fmt.Sprintf("%s.unverified-%d%s", stem, i+1, ext)
		}
		if _, err := os.Lstat(name); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := os.Rename(target, name); err != nil {
			return "", err
		}
		return name, nil
	}
	return "", errors.New("слишком много непроверенных файлов; удаление запрещено")
}
