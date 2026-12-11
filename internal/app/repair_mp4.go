package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// Both TS and MP4 repair use the same ordered, no-symlink source scanner.
func findRecoverableMP4(folder string) ([]string, error) {
	return postprocess.FindNumberedParts(folder, ".mp4")
}

// recoverSavedMP4 never deletes chunks or overwrites an existing output. In
// copy mode it tries the fMP4 joiner and then FFmpeg's independent concat
// muxer; requested re-encoding is explicit and only uses the chosen encoder.
func recoverSavedMP4(ctx context.Context, parts []string, target, encoder string) (int64, bool, error) {
	if len(parts) < 2 {
		return 0, false, errors.New("для MP4-восстановления нужны минимум две части")
	}
	if ext := strings.ToLower(filepath.Ext(target)); ext != ".mp4" && ext != ".mov" {
		return 0, false, errors.New("результат должен иметь расширение .mp4 или .mov")
	}
	if _, err := os.Lstat(target); err == nil {
		return 0, false, fmt.Errorf("результат уже существует: %s (перезапись запрещена)", target)
	} else if !os.IsNotExist(err) {
		return 0, false, err
	}
	if encoder != "copy" && encoder != "auto" {
		switch encoder {
		case "libx264", "h264_nvenc", "hevc_nvenc", "h264_videotoolbox", "hevc_videotoolbox":
		default:
			return 0, false, fmt.Errorf("неизвестный энкодер %q", encoder)
		}
		size, err := mediaprocess.MergePartsWithFFmpeg(ctx, parts, target, encoder)
		if err != nil {
			return 0, false, fmt.Errorf("перекодирование %s: %w; оригинальные части сохранены", encoder, err)
		}
		if err := mediaverify.VerifyRepairedMovie(ctx, target, parts); err != nil {
			if _, _, moveErr := quarantineUnverifiedOnce(target, parts); moveErr != nil {
				return 0, false, fmt.Errorf("итоговая проверка: %v; изоляция файла: %w", err, moveErr)
			}
			return 0, false, fmt.Errorf("итоговая проверка: %w; оригиналы сохранены", err)
		}
		return size, true, nil
	}
	if encoder == "auto" {
		size, _, copyErr := recoverSavedMP4(ctx, parts, target, "copy")
		if copyErr == nil {
			return size, false, nil
		}
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		gpu, err := automaticRepairGPU(ctx)
		if err != nil {
			return 0, false, fmt.Errorf("быстрая сборка: %v; %w", copyErr, err)
		}
		reportAutomaticRepairChoice(ctx, gpu)
		size, err = mediaprocess.MergePartsWithFFmpeg(ctx, parts, target, gpu)
		if err != nil {
			return 0, false, fmt.Errorf("быстрая сборка: %v; GPU %s: %w", copyErr, gpu, err)
		}
		if err = mediaverify.VerifyRepairedMovie(ctx, target, parts); err != nil {
			_, _, _ = quarantineUnverifiedOnce(target, parts)
			return 0, false, fmt.Errorf("GPU результат не прошёл проверку: %w", err)
		}
		return size, true, nil
	}

	if first, checkErr := firstRejectedOutput(target); checkErr != nil {
		return 0, false, checkErr
	} else if first != "" {
		// After a rejected native output, only the independent FFmpeg copy
		// muxer may be retried; never create unverified-2, -3, ...
		size, copyErr := remuxWithFFmpegCopy(ctx, parts, target, strings.TrimPrefix(strings.ToLower(filepath.Ext(target)), "."))
		if copyErr != nil {
			return 0, false, fmt.Errorf("предыдущая неудачная сборка %s уже сохранена: %w", filepath.Base(first), copyErr)
		}
		return size, false, nil
	}
	// Standalone MP4 parts with different SPS/PPS cannot safely share a
	// single output track, including via the native fMP4 joiner. Fragmented
	// pieces which cannot be independently probed are still allowed through
	// the native joiner and must pass post-assembly verification.
	var nativeErr error
	if ffmpeg, findErr := locateFFmpeg(); findErr == nil {
		if preflightErr := mediaverify.CheckCopyCompatibility(ctx, ffmpeg, parts); preflightErr != nil && mediaverify.AllIndependentlyProbeableParts(ctx, parts) {
			nativeErr = fmt.Errorf("нативное copy запрещено: %w", preflightErr)
		}
	}
	var size int64
	if nativeErr == nil {
		size, nativeErr = joinFragmentedMP4Context(ctx, parts, target)
	}
	if nativeErr == nil {
		if verification, verifyErr := mediaverify.Verify(ctx, target, 0); verifyErr == nil && verification.Status == "verified" {
			if _, seekErr := mediaverify.VerifySeek(ctx, target, verification.DurationSeconds); seekErr == nil {
				if durErr := mediaverify.VerifyAssembledDuration(ctx, parts, verification.DurationSeconds); durErr == nil {
					return size, false, nil
				} else {
					verifyErr = durErr
				}
			} else {
				verifyErr = seekErr
			}
			if _, _, moveErr := quarantineUnverifiedOnce(target, parts); moveErr != nil {
				return 0, false, fmt.Errorf("нативная MP4 сборка не прошла перемотку: %v; изоляция: %w", verifyErr, moveErr)
			}
			nativeErr = fmt.Errorf("нативная MP4 сборка не прошла перемотку: %w", verifyErr)
		} else {
			if verifyErr == nil {
				verifyErr = errors.New("FFprobe не подтвердил корректность готовой записи")
			}
			if _, _, quarantineErr := quarantineUnverifiedOnce(target, parts); quarantineErr != nil {
				return 0, false, fmt.Errorf("нативная сборка неверна: %v; не удалось сохранить подозрительный файл: %w", verifyErr, quarantineErr)
			}
			nativeErr = fmt.Errorf("результат нативной сборки не прошёл FFprobe: %w", verifyErr)
		}
	}
	size, ffmpegErr := remuxWithFFmpegCopy(ctx, parts, target, strings.TrimPrefix(strings.ToLower(filepath.Ext(target)), "."))
	if ffmpegErr == nil {
		return size, false, nil
	}
	return 0, false, fmt.Errorf("объединение MP4 без перекодирования не удалось: нативный сборщик: %v; FFmpeg: %v; диагностика: %s; оригинальные части сохранены; для самостоятельно читаемых MP4 попробуйте --merge-encoder libx264", nativeErr, ffmpegErr, diagnoseCaptureParts(ctx, parts))
}
