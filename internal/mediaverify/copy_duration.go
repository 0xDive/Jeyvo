package mediaverify

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/platform"
)

// readMediaPartDuration checks standalone parts only. HLS/fMP4 fragments can
// lack an independently readable header: that is not proof of corruption.
func readMediaPartDuration(ctx context.Context, probe, path string) (float64, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, err := platform.CommandContext(probeCtx, probe, "-v", "error", "-show_entries", "format=duration", "-of", "json", path).Output()
	if err != nil {
		return 0, false
	}
	var data struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(b, &data) != nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(data.Format.Duration, 64)
	return value, err == nil && value > 0 && value < 60*60*24*30 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func findCompanionFFprobe() (string, error) {
	ffmpegPath, err := ffmpeg.Find()
	if err != nil {
		return "", err
	}
	return ffmpeg.FindProbeFor(ffmpegPath)
}

// AllIndependentlyProbeableParts is used only to guard the native joiner.
// When independently readable parts are incompatible, do not join their
// bitstreams into one track even if the native muxer accepts them.
func AllIndependentlyProbeableParts(ctx context.Context, sources []string) bool {
	probe, err := findCompanionFFprobe()
	if err != nil {
		return false
	}
	for _, source := range sources {
		if _, ok := readMediaPartDuration(ctx, probe, source); !ok {
			return false
		}
	}
	return true
}

// VerifyAssembledDuration catches a copy which silently drops one or more
// complete, independently readable parts. It is deliberately advisory for
// fragmented HLS pieces, which often have no standalone FFprobe duration.
func VerifyAssembledDuration(ctx context.Context, sources []string, outputSeconds float64) error {
	if len(sources) < 2 || len(sources) > 128 {
		// Avoid launching thousands of processes on fragment-heavy streams.
		return nil
	}
	probe, err := findCompanionFFprobe()
	if err != nil {
		return nil
	}
	var expected float64
	for _, source := range sources {
		duration, ok := readMediaPartDuration(ctx, probe, source)
		if !ok {
			return nil
		}
		expected += duration
	}
	if expected <= 0 || outputSeconds <= 0 {
		return nil
	}
	// Allow short timestamp rounding and container padding while preventing
	// severe truncation or a broken timeline from being called "verified".
	tolerance := min(DurationTolerance(expected), math.Max(0.25, expected*0.07))
	if math.Abs(outputSeconds-expected) > tolerance {
		return fmt.Errorf("сумма частей %.1f с, но результат %.1f с — объединение неполное или временная шкала повреждена", expected, outputSeconds)
	}
	return nil
}

// CheckNativeCopyParts prevents the app's own fast muxer from combining
// incompatible bitstreams. A genuine fMP4 fragment may lack independent
// metadata, in which case the muxer is still allowed to try and post-verify.
func CheckNativeCopyParts(ctx context.Context, parts []string) error {
	if len(parts) < 2 || !AllIndependentlyProbeableParts(ctx, parts) {
		return nil
	}
	ffmpegPath, err := ffmpeg.Find()
	if err != nil {
		return nil
	}
	if err := CheckCopyCompatibility(ctx, ffmpegPath, parts); err != nil {
		return fmt.Errorf("нативное объединение без перекодирования запрещено: %w", err)
	}
	return nil
}

// VerifyRepairedMovie verifies both media metadata and real decoded frames at
// different seek points before allowing a repair job to update the library.
// It also requires a full FFmpeg decode and compatible codec parameters.
func VerifyRepairedMovie(ctx context.Context, movie string, sources []string) error {
	result, err := Verify(ctx, movie, 0)
	if err != nil {
		return err
	}
	if result.Status != "verified" {
		return fmt.Errorf("FFprobe не подтвердил исправность результата: %s", result.Status)
	}
	if _, err := VerifySeek(ctx, movie, result.DurationSeconds); err != nil {
		return fmt.Errorf("контрольные перемотки не пройдены: %w", err)
	}
	if err := VerifyAssembledDuration(ctx, sources, result.DurationSeconds); err != nil {
		return err
	}
	if err := VerifyDeep(ctx, movie); err != nil {
		return fmt.Errorf("исправленный файл не прошёл полное декодирование: %w", err)
	}
	return VerifyAppleCodecEnvelope(ctx, movie)
}
