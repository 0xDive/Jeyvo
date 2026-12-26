// Package mediaverify checks outputs before Jeyvo discards recovery chunks.
// FFprobe is optional: the native container check remains usable in a single Go binary.
package mediaverify

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/mediadiag"
)

type Result struct {
	DeepVerified bool    `json:"deep_verified,omitempty"`
	SeekChecks   int     `json:"seek_checks,omitempty"`
	VideoSeconds float64 `json:"video_seconds,omitempty"`
	AudioSeconds float64 `json:"audio_seconds,omitempty"`
	VideoFrames  int64   `json:"video_frames,omitempty"`

	Status          string    `json:"status"` // verified, basic, failed
	VideoCodec      string    `json:"video_codec,omitempty"`
	AudioCodec      string    `json:"audio_codec,omitempty"`
	DurationSeconds float64   `json:"duration_seconds,omitempty"`
	Width           int       `json:"width,omitempty"`
	Height          int       `json:"height,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
	Warning         string    `json:"warning,omitempty"`
}

// FullyDecoded accepts the legacy marker only for pre-migration records.
func (r Result) FullyDecoded() bool {
	return r.Status == "verified" && (r.DeepVerified || strings.HasPrefix(r.Warning, "Полная проверка декодирования FFmpeg пройдена"))
}

func Native(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 188 {
		return errors.New("файл слишком короткий")
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".ts" {
		b := make([]byte, 188*4)
		n, err := io.ReadFull(f, b)
		if err != nil && err != io.ErrUnexpectedEOF {
			return err
		}
		if n < 188 || b[0] != 0x47 {
			return errors.New("неверный MPEG-TS sync byte")
		}
		for at := 188; at+1 < n; at += 188 {
			if b[at] != 0x47 {
				return errors.New("повреждённый TS пакет")
			}
		}
		return nil
	}
	if ext != ".mp4" && ext != ".mov" {
		return errors.New("неизвестный контейнер видео")
	}
	var hasFTYP, hasMOOV, hasMDAT bool
	for offset := int64(0); offset < st.Size(); {
		if st.Size()-offset < 8 {
			return errors.New("обрезанный MP4 box")
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		header := make([]byte, 16)
		if _, err := io.ReadFull(f, header[:8]); err != nil {
			return err
		}
		length := uint64(binary.BigEndian.Uint32(header[:4]))
		typ := string(header[4:8])
		headSize := uint64(8)
		if length == 1 {
			if _, err := io.ReadFull(f, header[8:16]); err != nil {
				return err
			}
			length = binary.BigEndian.Uint64(header[8:16])
			headSize = 16
		}
		if length == 0 {
			length = uint64(st.Size() - offset)
		}
		if length < headSize || length > uint64(st.Size()-offset) {
			return fmt.Errorf("повреждённый MP4 box %s", typ)
		}
		switch typ {
		case "ftyp":
			hasFTYP = true
		case "moov":
			hasMOOV = true
		case "mdat":
			if length > headSize {
				hasMDAT = true
			}
		}
		offset += int64(length)
	}
	if !hasFTYP || !hasMOOV || !hasMDAT {
		return errors.New("нет необходимых MP4 box: ftyp/moov/mdat")
	}
	return nil
}

func ffprobe() (string, error) { return ffmpeg.FindProbe() }

func Verify(ctx context.Context, path string, expectedDuration float64) (Result, error) {
	result := Result{Status: "failed", CheckedAt: time.Now().UTC()}
	if err := Native(path); err != nil {
		return result, fmt.Errorf("проверка контейнера: %w", err)
	}
	probe, err := ffprobe()
	if err != nil {
		result.Status = "basic"
		result.Warning = "FFprobe не установлен; проверена только структура контейнера"
		return result, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name,width,height,duration,nb_frames", "-of", "json", path)
	hideCommandWindow(cmd)
	started := mediadiag.Start(ctx, cmd.Path, cmd.Args[1:])
	var probeStderr mediadiag.Tail
	cmd.Stderr = &probeStderr
	out, err := cmd.Output()
	mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], started, probeStderr.String(), probeStderr.Truncated(), err)
	if err != nil {
		// The previous version logged only "exit status 1", discarding the
		// actual codec/container error. Keep a bounded, single-line excerpt.
		message := strings.Join(strings.Fields(probeStderr.String()), " ")
		runes := []rune(message)
		if len(runes) > 500 {
			message = string(runes[len(runes)-500:])
		}
		if message != "" {
			return result, fmt.Errorf("FFprobe: %w: %s", err, message)
		}
		return result, fmt.Errorf("FFprobe: %w", err)
	}
	var info struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Duration  string `json:"duration"`
			Frames    string `json:"nb_frames"`
			CodecName string `json:"codec_name"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return result, fmt.Errorf("FFprobe JSON: %w", err)
	}
	for _, stream := range info.Streams {
		switch stream.CodecType {
		case "video":
			if result.VideoCodec == "" {
				result.VideoCodec = stream.CodecName
				result.VideoSeconds = durationNumber(stream.Duration)
				result.VideoFrames, _ = strconv.ParseInt(stream.Frames, 10, 64)
				result.Width = stream.Width
				result.Height = stream.Height
			}
		case "audio":
			if result.AudioCodec == "" {
				result.AudioCodec = stream.CodecName
				result.AudioSeconds = durationNumber(stream.Duration)
			}
		}
	}
	if result.VideoCodec == "" {
		return result, errors.New("FFprobe не обнаружил видеодорожку")
	}
	if value, err := strconv.ParseFloat(info.Format.Duration, 64); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
		result.DurationSeconds = value
	}
	if result.DurationSeconds <= 0 {
		return result, errors.New("FFprobe не определил длительность видео")
	}
	if result.VideoSeconds > 0 && result.AudioSeconds > 0 && math.Abs(result.VideoSeconds-result.AudioSeconds) > DurationTolerance(result.VideoSeconds) {
		return result, fmt.Errorf("длительность дорожек расходится: видео %.2f с, звук %.2f с", result.VideoSeconds, result.AudioSeconds)
	}
	if err := verifyDurationTolerance(result.DurationSeconds, expectedDuration); err != nil {
		return result, err
	}

	result.Status = "verified"
	result.Warning = "Проверены структура и метаданные FFprobe; декодирование кадров не проводилось"
	return result, nil
}

// Captured HLS EXTINF durations are approximate, but a muxed movie must not
// invent extra hours of playback due to a non-contiguous timebase. Compare
// both sides; previously only abnormally short files were rejected.
func DurationTolerance(seconds float64) float64 { return max(2.5, min(15, seconds*0.001)) }

func verifyDurationTolerance(actual, expected float64) error {
	if expected <= 0 || actual <= 0 {
		return nil
	}
	tolerance := DurationTolerance(expected)
	if actual+tolerance < expected {
		return fmt.Errorf("длительность меньше ожидаемой: %.1f из %.1f сек", actual, expected)
	}
	if actual > expected+tolerance {
		return fmt.Errorf("длительность больше ожидаемой: %.1f вместо %.1f сек; возможны скачки PTS/DTS", actual, expected)
	}
	return nil
}
