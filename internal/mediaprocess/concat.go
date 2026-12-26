package mediaprocess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/platform"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// ErrJoinEncoder distinguishes a failed encoding pass from probe, file
// validation and publication errors that another encoder cannot fix.
var ErrJoinEncoder = errors.New("ошибка кодирования при объединении")

// MergePartsWithFFmpeg builds a single continuous presentation timeline from
// independently demuxed and decoded recording parts. This is deliberately NOT
// concat demuxer + stream copy: MP4 tracks cannot safely switch H.264 SPS/PPS
// or Main/High profile in the middle of one track. Re-encoding is explicit.
//
// The caller chooses the encoder according to the recording or repair policy.
// Sources are always preserved; the caller owns their lifecycle after commit.
func MergePartsWithFFmpeg(ctx context.Context, sources []string, target, encoder string) (int64, error) {
	if len(sources) == 0 || len(sources) == 1 && !strings.EqualFold(filepath.Ext(sources[0]), ".ts") {
		return 0, errors.New("для объединения нужно не меньше двух частей или один TS")
	}
	switch encoder {
	case "h264_nvenc", "hevc_nvenc", "h264_videotoolbox", "hevc_videotoolbox", "libx264":
	default:
		return 0, fmt.Errorf("неподдерживаемый энкодер %q: h264_nvenc, hevc_nvenc, h264_videotoolbox, hevc_videotoolbox или libx264", encoder)
	}
	ext := strings.ToLower(filepath.Ext(target))
	if ext != ".mp4" && ext != ".mov" {
		return 0, errors.New("результат должен быть .mp4 или .mov")
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(targetAbs); err == nil {
		return 0, fmt.Errorf("итоговый файл уже существует: %s", targetAbs)
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	ffmpegPath, err := ffmpeg.Find()
	if err != nil {
		return 0, errors.New("для перекодирования нужен FFmpeg с выбранным энкодером")
	}
	probe, err := ffmpeg.FindProbeFor(ffmpegPath)
	if err != nil {
		return 0, errors.New("для проверки исходных частей нужен FFprobe")
	}

	ctx, cancel := context.WithTimeout(ctx, 18*time.Hour)
	defer cancel()
	if sink, ok := ffmpeg.Reporter(ctx); ok {
		sink.Report(ffmpeg.Progress{Variant: "Подготовка видео", Stage: "Проверка частей и параметров кодека", UpdatedAt: time.Now().UTC()})
	}
	type stream struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	}
	type probeResult struct {
		Streams []stream `json:"streams"`
	}
	var sourcesAbs []string
	var dimensions [][2]int
	width, height := 0, 0
	var hasAudio bool
	for i, source := range sources {
		abs, err := filepath.Abs(source)
		if err != nil {
			return 0, err
		}
		if filepath.Clean(abs) == filepath.Clean(targetAbs) {
			return 0, errors.New("путь результата совпадает с исходником")
		}
		if strings.ContainsAny(abs, "\x00\r\n") {
			return 0, errors.New("недопустимые символы в пути к файлу")
		}
		switch strings.ToLower(filepath.Ext(abs)) {
		case ".mp4", ".mov", ".ts":
		default:
			return 0, fmt.Errorf("неподдерживаемый файл: %s", filepath.Base(abs))
		}
		stat, err := os.Stat(abs)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", abs, err)
		}
		if stat.IsDir() || stat.Size() < 1024 {
			return 0, fmt.Errorf("файл отсутствует или пуст: %s", abs)
		}
		output, err := platform.CommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height", "-of", "json", abs).Output()
		if err != nil {
			return 0, fmt.Errorf("FFprobe не прочитал часть %s: %w", filepath.Base(abs), err)
		}
		var media probeResult
		if err := json.Unmarshal(output, &media); err != nil {
			return 0, fmt.Errorf("не удалось прочитать дорожки %s: %w", filepath.Base(abs), err)
		}
		videoFound, audioFound := false, false
		for _, s := range media.Streams {
			switch s.CodecType {
			case "video":
				if !videoFound {
					videoFound = true
					if i == 0 {
						width, height = s.Width, s.Height
					}
					dimensions = append(dimensions, [2]int{s.Width, s.Height})
				}
			case "audio":
				audioFound = true
			}
		}
		if !videoFound {
			return 0, fmt.Errorf("в части %s нет видеодорожки", filepath.Base(abs))
		}
		if i == 0 {
			hasAudio = audioFound
		} else if audioFound != hasAudio {
			// Never silently drop the sound of a single part or invent it.
			return 0, fmt.Errorf("в части %s отличается наличие аудиодорожки", filepath.Base(abs))
		}
		sourcesAbs = append(sourcesAbs, abs)
	}
	if width <= 0 || height <= 0 || width > 16384 || height > 16384 {
		return 0, errors.New("не удалось определить допустимое разрешение итогового видео")
	}
	if err := os.MkdirAll(filepath.Dir(targetAbs), 0750); err != nil {
		return 0, err
	}
	tmp := strings.TrimSuffix(targetAbs, ext) + ".joining" + ext
	if _, err := os.Stat(tmp); err == nil {
		return 0, fmt.Errorf("временный файл уже существует: %s", tmp)
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	defer os.Remove(tmp)

	graph := concatFilterGraph(dimensions, width, height, hasAudio)
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-progress", "pipe:1", "-nostats"}
	// Each input gets its own demuxer and decoder. In particular, part03's
	// High profile must not inherit part01's Main-profile avcC extradata.
	options := ffmpeg.EncodingOptions(ctx)
	// Avoid starting a full decoder thread pool for every input in a
	// multi-gap capture. The concat filter reads these parts in sequence.
	limit := ffmpeg.ResourceLimits(ctx).Threads
	if limit > 0 {
		args = append(args, "-filter_complex_threads", strconv.Itoa(limit))
	}
	decodeThreads := concatDecoderThreads(len(sourcesAbs), runtime.GOMAXPROCS(0), limit)
	for _, source := range sourcesAbs {
		if decodeThreads > 0 {
			args = append(args, "-threads:v", strconv.Itoa(decodeThreads))
		}
		// Hardware decode is an opt-in. Do not request CUDA surfaces: the
		// concat/setpts graph expects software-visible frames. FFmpeg may
		// transfer decoded frames to RAM before filtering/encoding.
		if options.HardwareDecode && strings.HasSuffix(encoder, "_nvenc") {
			args = append(args, "-hwaccel", "cuda")
		} else if options.HardwareDecode && strings.HasSuffix(encoder, "_videotoolbox") {
			args = append(args, "-hwaccel", "videotoolbox")
		}
		if len(sourcesAbs) == 1 {
			// Share the TS demuxer's discontinuity correction across tracks.
			args = append(args, "-dts_delta_threshold", "1", "-sn", "-dn", "-i", source)
		} else {
			args = append(args, "-an", "-sn", "-dn", "-i", source)
		}
	}
	// Sparse HLS video may stall for seconds while audio continues. Let
	// concat pull audio independently instead of sharing the video demuxer.
	if hasAudio && len(sourcesAbs) > 1 {
		for _, source := range sourcesAbs {
			args = append(args, "-vn", "-sn", "-dn", "-i", source)
		}
	}
	args = append(args, "-filter_complex", graph, "-map", "[v]", "-max_muxing_queue_size", "4096")
	if hasAudio {
		args = append(args, "-map", "[a]")
	}
	args = append(args, "-c:v", encoder, "-pix_fmt", "yuv420p")
	qualityArgs, err := ffmpeg.EncoderQualityArgs(encoder, options.Profile)
	if err != nil {
		return 0, err
	}
	args = append(args, qualityArgs...)
	if encoder == "hevc_nvenc" || encoder == "hevc_videotoolbox" {
		args = append(args, "-tag:v", "hvc1")
	}
	if hasAudio {
		args = append(args, "-c:a", "aac", "-ar", "48000", "-ac", "2", "-b:a", "192k")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-movflags", "+faststart", "-f", strings.TrimPrefix(ext, "."), tmp)
	cmd := platform.CommandContext(ctx, ffmpegPath, args...)
	cmd.WaitDelay = 5 * time.Second
	output, err := ffmpeg.Run(ctx, cmd)
	if err != nil {
		if errors.Is(err, ffmpeg.ErrDiskReserve) || errors.Is(err, ffmpeg.ErrTimelineExceeded) || strings.Contains(strings.ToLower(output), "no space left") {
			return 0, err
		}
		message := strings.TrimSpace(output)
		if len(message) > 1800 {
			message = message[len(message)-1800:]
		}
		return 0, fmt.Errorf("%w (%s): %w: %s", ErrJoinEncoder, encoder, err, message)
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return 0, fmt.Errorf("FFmpeg не создал итоговый файл: %w", err)
	}
	if info.Size() < 1024 {
		return 0, errors.New("FFmpeg создал пустой итоговый файл")
	}
	verified, err := platform.CommandContext(ctx, probe, "-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name", "-of", "json", tmp).CombinedOutput()
	if err != nil || !bytes.Contains(verified, []byte("\"duration\"")) || !bytes.Contains(verified, []byte("\"video\"")) {
		return 0, errors.New("FFprobe не подтвердил видеодорожку и длительность итогового MP4")
	}
	var result struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(verified, &result); err != nil {
		return 0, err
	}
	dur, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil || dur <= 0 {
		return 0, errors.New("неверная длительность результата")
	}
	// A second repair process must never replace a finished file which
	// appeared while encoding. os.Rename alone can overwrite on Unix.
	if err := os.Link(tmp, targetAbs); err != nil {
		if renameErr := postprocess.PublishRepairRename(tmp, targetAbs); renameErr != nil {
			return 0, fmt.Errorf("не удалось безопасно сохранить итоговый MP4 (link: %v): %w", err, renameErr)
		}
	}
	return info.Size(), nil
}

// concatFilterGraph avoids the CPU bicubic scaler when input dimensions
// already match. All parts still get independent PTS and audio normalization.
func concatFilterGraph(dimensions [][2]int, width, height int, hasAudio bool) string {
	var graph strings.Builder
	var labels strings.Builder
	for i := range dimensions {
		// Scaling every part via bicubic used to cost a CPU filter pass even
		// when Twitch had not changed resolution. Only resize parts that
		// differ from the chosen output dimensions.
		filters := "settb=AVTB,setpts=PTS-STARTPTS"
		if dimensions[i][0] != width || dimensions[i][1] != height {
			filters += fmt.Sprintf(",scale=%d:%d:flags=bicubic:force_original_aspect_ratio=decrease:force_divisible_by=2,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", width, height, width, height)
		}
		filters += ",setsar=1,format=yuv420p"
		fmt.Fprintf(&graph, "[%d:v:0]%s[v%d];", i, filters, i)
		if hasAudio {
			// The audio segments also need their own zero-based PTS. All
			// output audio is normalized to a single AAC/stereo track.
			audioInput := len(dimensions) + i
			if len(dimensions) == 1 {
				audioInput = 0
			}
			fmt.Fprintf(&graph, "[%d:a:0]asetpts=PTS-STARTPTS,aresample=48000:async=1:first_pts=0,aformat=channel_layouts=stereo[a%d];", audioInput, i)
		}
		fmt.Fprintf(&labels, "[v%d]", i)
		if hasAudio {
			fmt.Fprintf(&labels, "[a%d]", i)
		}
	}
	if hasAudio {
		fmt.Fprintf(&graph, "%sconcat=n=%d:v=1:a=1[v][a]", labels.String(), len(dimensions))
	} else {
		fmt.Fprintf(&graph, "%sconcat=n=%d:v=1:a=0[v]", labels.String(), len(dimensions))
	}
	return graph.String()
}

// Concat normally consumes one video input at a time. Dividing the CPU count
// by the number of files starves the active decoder on a long sequence. Bound
// idle decoder pools separately and keep the tighter live recording limit.
func concatDecoderThreads(inputs, cpus, liveLimit int) int {
	if inputs <= 1 {
		return liveLimit
	}
	if liveLimit > 0 {
		return max(1, min(liveLimit, 2*liveLimit/inputs))
	}
	return max(1, min(4, cpus, 32/inputs))
}
