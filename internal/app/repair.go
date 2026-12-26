package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/mediadiag"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// findRecoverableTS preserves the CLI entry point while the shared archive
// scanner and its safety checks live in postprocess.
func findRecoverableTS(folder string) ([]string, error) {
	return postprocess.FindNumberedParts(folder, ".ts")
}

// recoverSavedTS first attempts a lossless native remux. When TS chunks use
// incompatible H.264 parameter sets, a user-selected encoder can normalize
// all parts with FFmpeg. This never deletes the source files or overwrites a
// completed target. In particular, copy NEVER starts a software encoder.
func recoverSavedTS(ctx context.Context, paths []string, target, container, encoder string) (size int64, encoded bool, err error) {
	switch encoder {
	case "auto", "copy", "h264_nvenc", "hevc_nvenc", "h264_videotoolbox", "hevc_videotoolbox", "libx264":
	default:
		return 0, false, fmt.Errorf("неизвестный энкодер %q", encoder)
	}
	singleTS := len(paths) == 1 && strings.EqualFold(filepath.Ext(paths[0]), ".ts") && container == "mp4"
	if singleTS && encoder != "copy" && encoder != "auto" {
		size, err = mediaprocess.MergePartsWithFFmpeg(ctx, paths, target, encoder)
		if err != nil {
			return 0, false, err
		}
		return verifyEncodedTS(ctx, paths, target, size)
	}
	if encoder == "auto" {
		size, _, copyErr := recoverSavedTS(ctx, paths, target, container, "copy")
		if copyErr == nil {
			return size, false, nil
		}
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		if singleTS {
			if !errors.Is(copyErr, errJoinNeedsEncoding) {
				return 0, false, copyErr
			}
			opts := encodingOptions(ctx)
			settings := Settings{EncodeProfile: opts.Profile, HardwareDecode: opts.HardwareDecode}
			size, err = encodeJoinedMP4(ctx, paths, target, settings, nil, func(stage string) {
				mediadiag.Emit(ctx, mediadiag.Event{Tool: "ffmpeg", Stage: "decision", Message: stage})
			})
			if err != nil {
				return 0, false, errors.Join(copyErr, err)
			}
			return verifyEncodedTS(ctx, paths, target, size)
		}
		gpu, err := automaticRepairGPU(ctx)
		if err != nil {
			return 0, false, fmt.Errorf("быстрая сборка: %v; %w", copyErr, err)
		}
		reportAutomaticRepairChoice(ctx, gpu)
		size, err = mediaprocess.MergePartsWithFFmpeg(ctx, paths, target, gpu)
		if err != nil {
			return 0, false, fmt.Errorf("быстрая сборка: %v; GPU %s: %w", copyErr, gpu, err)
		}
		if err = mediaverify.VerifyRepairedMovie(ctx, target, paths); err != nil {
			_, _, _ = quarantineUnverifiedOnce(target, paths)
			return 0, false, fmt.Errorf("GPU результат не прошёл проверку: %w", err)
		}
		return size, true, nil
	}

	// Cross-platform safe copy: use the standard FFmpeg MP4 muxer for a
	// manually requested recovery as well. A native Go-muxed MP4 can pass
	// software decoding while still break Apple's hardware decoder. Never
	// advertise it as repaired, and never delete original TS parts here.
	if encoder == "copy" && (container == "mp4" || container == "mov") {
		size, err := remuxWithFFmpegCopy(ctx, paths, target, container)
		if err != nil {
			return 0, false, fmt.Errorf("FFmpeg copy отклонён: %w (исходные TS сохранены)", err)
		}
		if err := mediaverify.VerifyRepairedMovie(ctx, target, paths); err != nil {
			_, _, _ = quarantineUnverifiedOnce(target, paths)
			return 0, false, fmt.Errorf("результат copy не прошёл декодирование/контроль длительности: %w", err)
		}
		if err := mediaverify.VerifyAppleCodecEnvelope(ctx, target); err != nil {
			_, _, _ = quarantineUnverifiedOnce(target, paths)
			return 0, false, fmt.Errorf("MP4 не соответствует совместимому профилю QuickTime: %w", err)
		}
		return size, false, nil
	}

	// A previous failed attempt has already left one full-sized rejected
	// MP4. Avoid writing the same rejected movie repeatedly on every retry.
	if encoder == "copy" && container != "ts" {
		if first, checkErr := firstRejectedOutput(target); checkErr != nil {
			return 0, false, checkErr
		} else if first != "" {
			size, copyErr := remuxWithFFmpegCopy(ctx, paths, target, container)
			if copyErr != nil {
				return 0, false, fmt.Errorf("предыдущая сборка уже сохранена как %s; повтор без новой копии: %w", filepath.Base(first), copyErr)
			}
			return size, false, nil
		}
	}
	if container != "ts" && len(paths) > 1 {
		if ffmpeg, findErr := locateFFmpeg(); findErr == nil {
			if preflightErr := mediaverify.CheckCopyCompatibility(ctx, ffmpeg, paths); preflightErr != nil && mediaverify.AllIndependentlyProbeableParts(ctx, paths) {
				err = fmt.Errorf("нативная сборка с несовместимыми параметрами TS запрещена: %w", preflightErr)
			}
		}
	}
	if err == nil {
		size, err = remuxTSInputsContext(ctx, paths, target, container)
	}
	if err == nil {
		// A successful return from the native muxer does NOT mean that the
		// resulting MP4 is readable. This path is also used by manual repair.
		if verification, verifyErr := mediaverify.Verify(ctx, target, 0); verifyErr == nil && verification.Status == "verified" {
			if _, seekErr := mediaverify.VerifySeek(ctx, target, verification.DurationSeconds); seekErr == nil {
				if durErr := mediaverify.VerifyAssembledDuration(ctx, paths, verification.DurationSeconds); durErr == nil {
					return size, false, nil
				} else {
					verifyErr = durErr
				}
			} else {
				verifyErr = seekErr
			}
			if _, _, moveErr := quarantineUnverifiedOnce(target, paths); moveErr != nil {
				return 0, false, fmt.Errorf("нативный MP4 не прошёл контрольную перемотку (%v), изоляция не удалась: %w", verifyErr, moveErr)
			}
			// Keep the original parts for the independent copy attempt.
			err = fmt.Errorf("нативная сборка не прошла перемотку: %w", verifyErr)
		} else {
			if verifyErr == nil {
				verifyErr = errors.New("FFprobe не подтвердил полноценную проверку результата")
			}
			if _, _, moveErr := quarantineUnverifiedOnce(target, paths); moveErr != nil {
				return 0, false, fmt.Errorf("нативный MP4 не прошёл проверку (%v), не удалось изолировать файл: %w", verifyErr, moveErr)
			}
			// Only retry stream-copy if the native mux understood the codecs.
			// Incompatible SPS/PPS must not be joined into one MP4 track.
			size, fallbackErr := remuxWithFFmpegCopy(ctx, paths, target, container)
			if fallbackErr == nil {
				return size, false, nil
			}
			err = fmt.Errorf("нативный MP4 не прошёл проверку: %v; FFmpeg copy: %w", verifyErr, fallbackErr)
		}
	}
	if encoder == "copy" {
		return 0, false, fmt.Errorf("объединение без перекодирования: %w; попробуйте --merge-encoder libx264 или доступный GPU-энкодер", err)
	}
	// FFmpeg does not receive any temporary file from the failed native
	// attempt: remuxTSInputs removes .remux.part on an error.
	losslessErr := err
	size, err = mediaprocess.MergePartsWithFFmpeg(ctx, paths, target, encoder)
	if err != nil {
		return 0, false, fmt.Errorf("без перекодирования: %v; перекодирование %s: %w", losslessErr, encoder, err)
	}
	return verifyEncodedTS(ctx, paths, target, size)
}

func verifyEncodedTS(ctx context.Context, paths []string, target string, size int64) (int64, bool, error) {
	if verifyErr := mediaverify.VerifyRepairedMovie(ctx, target, paths); verifyErr != nil {
		if _, _, moveErr := quarantineUnverifiedOnce(target, paths); moveErr != nil {
			return 0, false, fmt.Errorf("перекодированный MP4 не прошёл проверку: %v; не удалось изолировать: %w", verifyErr, moveErr)
		}
		return 0, false, fmt.Errorf("перекодированный MP4 не прошёл проверку: %w", verifyErr)
	}
	return size, true, nil
}
