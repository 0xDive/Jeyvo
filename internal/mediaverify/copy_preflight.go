package mediaverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/media"
	"github.com/0xDive/jeyvo/internal/mediadiag"
	"github.com/0xDive/jeyvo/internal/monitoring"
	"github.com/0xDive/jeyvo/internal/platform"
)

// The FFmpeg concat demuxer accepts many incompatible parts and can emit an
// MP4 with valid metadata but broken frames after a codec parameter change.
// Comparing the extradata hash catches H.264 SPS/PPS and HEVC VPS/SPS/PPS
// changes that plain codec+resolution comparisons miss. Fail closed when
// that signature is absent: use independently decoded GPU re-encoding.
// copyStreamSignature identifies stream properties that must remain stable.
type copyStreamSignature struct {
	Type           string `json:"codec_type"`
	Codec          string `json:"codec_name"`
	Profile        string `json:"profile"`
	Level          int    `json:"level"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Format         string `json:"pix_fmt"`
	SAR            string `json:"sample_aspect_ratio"`
	ColorRange     string `json:"color_range"`
	ColorSpace     string `json:"color_space"`
	ColorTransfer  string `json:"color_transfer"`
	ColorPrimaries string `json:"color_primaries"`
	SampleRate     string `json:"sample_rate"`
	Channels       int    `json:"channels"`
	ChannelLayout  string `json:"channel_layout"`
	Extradata      string `json:"extradata_hash"`
}

// ErrStreamMismatch requires successful probes of both parts. A failed
// probe must never trigger automatic transcoding.
var ErrStreamMismatch = errors.New("кодеки, параметры или SPS/PPS не совпадают")

// CheckCopyCompatibility fails closed when H.264/H.265 parameters,
// audio tracks or stream signatures differ between recorded parts.
func CheckCopyCompatibility(ctx context.Context, ffmpegPath string, sources []string) error {
	return CheckCopyWithGaps(ctx, ffmpegPath, sources, nil)
}

func CheckCopyWithGaps(ctx context.Context, ffmpegPath string, sources []string, gaps *media.TSGapScan) error {
	if len(sources) == 0 {
		return errors.New("нет частей для копирования")
	}
	probe, err := ffmpeg.FindProbeFor(ffmpegPath)
	if err != nil {
		return errors.New("для безопасного копирования частей требуется FFprobe")
	}
	var baseline []copyStreamSignature
	for i, source := range sources {
		timeout, cancel := context.WithTimeout(ctx, 40*time.Second)
		cmd := platform.CommandContext(timeout, probe,
			"-v", "error", "-show_data_hash", "sha256",
			"-show_entries", "stream=codec_type,codec_name,profile,level,width,height,pix_fmt,sample_aspect_ratio,color_range,color_space,color_transfer,color_primaries,sample_rate,channels,channel_layout,extradata_hash",
			"-of", "json", source)
		// FFprobe may print a valid JSON stream list and a warning to stderr.
		// Keep them separate so warnings cannot corrupt the stream description.
		var stderr mediadiag.Tail
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		expired := timeout.Err()
		cancel()
		if err != nil {
			// Do not expose the source path or signed URLs in diagnostics.
			if expired != nil {
				return fmt.Errorf("часть %d: время проверки FFprobe истекло: %w", i+1, expired)
			}
			detail := strings.TrimSpace(stderr.String())
			detail = strings.ReplaceAll(detail, source, "[исходная часть]")
			detail = strings.ReplaceAll(detail, filepath.Base(source), "[исходная часть]")
			detail = monitoring.Redact(detail)
			if detail == "" {
				detail = copyProbeFailure(source)
			}
			return fmt.Errorf("часть %d: FFprobe не определил совместимость потоков: %w: %s", i+1, err, detail)
		}
		var result struct {
			Streams []copyStreamSignature `json:"streams"`
		}
		if err := json.Unmarshal(out, &result); err != nil {
			return fmt.Errorf("часть %d: некорректные данные FFprobe: %w", i+1, err)
		}
		var streams []copyStreamSignature
		var video, audio int
		for _, stream := range result.Streams {
			switch stream.Type {
			case "video":
				video++
				if stream.Codec == "" || stream.Width <= 0 || stream.Height <= 0 ||
					((stream.Codec == "h264" || stream.Codec == "hevc") && !strings.HasPrefix(stream.Extradata, "SHA256:")) {
					return fmt.Errorf("часть %d: нет достоверной сигнатуры видеокодека; копировать небезопасно", i+1)
				}
				streams = append(streams, stream)
			case "audio":
				audio++
				streams = append(streams, stream)
			}
		}
		if video != 1 || audio > 1 {
			return fmt.Errorf("часть %d: требуется одна видеодорожка и не более одной аудиодорожки", i+1)
		}
		if i == 0 {
			baseline = streams
			continue
		}
		if !reflect.DeepEqual(baseline, streams) {
			return fmt.Errorf("часть %d: %w; безопасное копирование невозможно, требуется отдельное перекодирование", i+1, ErrStreamMismatch)
		}
	}
	// Probe stream headers alone cannot identify a parameter change *inside*
	// an HLS part. Parse every PES and compare H.264 SPS/PPS across parts.
	allTS := true
	for _, src := range sources {
		if !strings.EqualFold(filepath.Ext(src), ".ts") {
			allTS = false
			break
		}
	}
	if allTS {
		if err := media.CheckTSWithGaps(ctx, sources, gaps); err != nil {
			return fmt.Errorf("H.264/AAC изменились или повреждены внутри TS: %w", err)
		}
	}
	return nil
}

// A failed process may exit without stderr, especially on truncated fMP4.
// Read only the box header. Never treat this diagnostic as a repair.
func copyProbeFailure(path string) string {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "исходная часть отсутствует"
	}
	if err != nil {
		return "исходная часть недоступна для чтения"
	}
	defer f.Close()
	var head [8]byte
	n, err := f.Read(head[:])
	if n == 0 {
		return "нет данных в исходной части"
	}
	if n < 8 || err != nil {
		return "неполный заголовок исходной части"
	}
	if strings.EqualFold(filepath.Ext(path), ".mp4") {
		switch string(head[4:]) {
		case "moof", "mdat", "styp":
			return "фрагмент MP4 начинается без заголовка инициализации. Сохраните исходники для восстановления"
		}
	}
	return "FFprobe не распознал потоки. Проверьте исходную часть и установку FFprobe"
}
