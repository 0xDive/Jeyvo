package mediaverify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
)

// ErrSeekCheckUnavailable means a recording has not been tested for real
// random-access playback. It must never be reported as a passed seek test.
var ErrSeekCheckUnavailable = errors.New("для проверки перемотки нужен FFmpeg")

// VerifySeek checks decoded pictures at independent positions. Container and
// FFprobe metadata can be valid even when an MP4's sample index/timestamps
// make actual seeks fail. It is intentionally a bounded sample, not a claim
// of full decoding. This function never changes the media and never encodes
// the video being checked; tiny JPEG frames are produced in memory only.
func VerifySeek(ctx context.Context, path string, duration float64) (int, error) {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".mp4" && ext != ".mov" {
		return 0, nil // TS files have no MP4 index to check
	}
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, errors.New("невозможно проверить перемотку: неизвестна длительность")
	}
	binary, err := ffmpeg.Find()
	if err != nil {
		return 0, ErrSeekCheckUnavailable
	}
	// Check both near the beginning and after several independent seeks. For
	// very short recordings avoid positions too close to the final frame.
	positions := []float64{0}
	if duration > 4 {
		positions = append(positions, duration*0.22, duration*0.53, duration*0.82)
	}
	checked := 0
	for _, at := range positions {
		if at >= duration-0.4 {
			at = math.Max(0, duration-0.5)
		}
		if err := ctx.Err(); err != nil {
			return checked, err
		}
		sampleCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		// Input-side seeking is deliberate: it exercises the MP4 seek table, not
		// a sequential decode from time zero that can conceal a broken index.
		cmd := exec.CommandContext(sampleCtx, binary,
			"-hide_banner", "-nostdin", "-loglevel", "error", "-ss", fmt.Sprintf("%.3f", at),
			"-i", path, "-map", "0:v:0", "-an", "-sn", "-dn",
			"-frames:v", "1", "-vf", "scale=160:-2", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
		hideCommandWindow(cmd)
		// FFmpeg's JPEG is small (160px), so a limited, in-memory result is safe.
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		result, err := cmd.Output()
		timedOut := sampleCtx.Err()
		cancel()
		if err != nil || timedOut != nil || len(result) < 4 || !bytes.HasPrefix(result, []byte{0xff, 0xd8}) || !bytes.HasSuffix(result, []byte{0xff, 0xd9}) {
			detail := strings.Join(strings.Fields(stderr.String()), " ")
			if len(detail) > 240 {
				detail = detail[len(detail)-240:]
			}
			if detail == "" {
				detail = "FFmpeg не смог извлечь кадр после перемотки"
			}
			if timedOut != nil {
				detail = "тайм-аут чтения кадра после перемотки"
			}
			return checked, fmt.Errorf("MP4 не прошёл проверку перемотки на %.1f с: %s", at, detail)
		}
		checked++
	}
	return checked, nil
}
