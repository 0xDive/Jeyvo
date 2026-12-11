package mediaverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/media"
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

// CheckCopyCompatibility fails closed when H.264/H.265 parameters,
// audio tracks or stream signatures differ between recorded parts.
func CheckCopyCompatibility(ctx context.Context, ffmpegPath string, sources []string) error {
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
		out, err := platform.CommandContext(timeout, probe,
			"-v", "error", "-show_data_hash", "sha256",
			"-show_entries", "stream=codec_type,codec_name,profile,level,width,height,pix_fmt,sample_aspect_ratio,color_range,color_space,color_transfer,color_primaries,sample_rate,channels,channel_layout,extradata_hash",
			"-of", "json", source).CombinedOutput()
		cancel()
		if err != nil {
			// Output() loses FFprobe's stderr, turning a useful explanation
			// (e.g. a missing init/moov or invalid packet) into "exit status 1".
			// Do not expose the source path or signed URLs in diagnostics.
			detail := strings.TrimSpace(string(out))
			detail = strings.ReplaceAll(detail, source, "[исходная часть]")
			detail = strings.ReplaceAll(detail, filepath.Base(source), "[исходная часть]")
			detail = monitoring.Redact(detail)
			if detail == "" {
				detail = "FFprobe не вывел подробностей"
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
			return fmt.Errorf("часть %d: кодеки, параметры или SPS/PPS не совпадают; безопасное копирование невозможно, требуется отдельное перекодирование", i+1)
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
		if err := media.CheckTSCodecStability(ctx, sources); err != nil {
			return fmt.Errorf("H.264/AAC изменились или повреждены внутри TS: %w", err)
		}
	}
	return nil
}
