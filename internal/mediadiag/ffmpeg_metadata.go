package mediadiag

// Metadata for the journal is derived strictly from allowlisted FFmpeg flags
// and validated numeric progress. NEVER persist raw arguments: -i, -filter_*,
// HLS manifests and output paths frequently contain credentials/private paths.

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var safeMediaValue = regexp.MustCompile(`^[A-Za-z0-9_.+:-]{1,48}$`)
var safeNumericValue = regexp.MustCompile(`^[+-]?(?:\d{1,13})(?:\.\d{1,6})?(?:x|kbits/s|Mbits/s|N/A)?$`)

var logArgs = map[string]string{
	"-c": "codec", "-codec": "codec", "-c:v": "video_encoder", "-codec:v": "video_encoder", "-vcodec": "video_encoder",
	"-c:a": "audio_encoder", "-codec:a": "audio_encoder", "-acodec": "audio_encoder",
	"-hwaccel": "hw_decode", "-hwaccel_output_format": "decode_format", "-preset": "preset",
	"-pix_fmt": "pixel_format", "-crf": "crf", "-cq": "cq", "-qp": "qp", "-q:v": "video_quality",
	"-b:v": "video_bitrate", "-b:a": "audio_bitrate", "-maxrate": "max_bitrate", "-r": "output_fps",
	"-s": "resolution", "-threads": "threads", "-fps_mode:v:0": "fps_mode", "-allow_sw": "allow_software",
	"-f": "container", "-movflags": "movflags", "-loglevel": "loglevel", "-v": "loglevel",
}

func shortCodec(encoder string) string {
	switch {
	case strings.HasPrefix(encoder, "h264"), encoder == "libx264":
		return "H.264"
	case strings.HasPrefix(encoder, "hevc"), encoder == "libx265":
		return "H.265/HEVC"
	case strings.HasPrefix(encoder, "av1"), encoder == "libaom-av1", encoder == "libsvtav1":
		return "AV1"
	case strings.HasPrefix(encoder, "vp9"), encoder == "libvpx-vp9":
		return "VP9"
	case encoder == "copy":
		return "Копирование"
	default:
		return encoder
	}
}

// DescribeFFmpegArgs exposes *requested* processing, not measured GPU use.
// A successful FFmpeg run confirms that the requested encoder worked; it does
// not provide GPU load or guarantee hardware-assisted decoding.
func DescribeFFmpegArgs(tool string, args []string) map[string]string {
	meta := map[string]string{}
	if strings.Contains(strings.ToLower(filepath.Base(tool)), "ffprobe") {
		return map[string]string{"mode": "probe", "engine": "FFprobe", "backend": "none"}
	}
	meta["engine"] = "FFmpeg"
	inputs := 0
	hasVideoFilter, hasAudioFilter := false, false
	beforeInput := true
	for i := 0; i < len(args); i++ {
		key := args[i]
		if key == "-i" {
			if i+1 < len(args) {
				inputs++
				i++
			}
			beforeInput = false
			continue
		}
		if key == "-vf" || key == "-filter:v" || key == "-filter_complex" {
			hasVideoFilter = true
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if key == "-af" || key == "-filter:a" {
			hasAudioFilter = true
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if key == "-map" {
			if i+1 < len(args) {
				i++
			}
			continue
		}
		dest, ok := logArgs[key]
		if !ok {
			continue
		}
		if i+1 >= len(args) {
			continue
		}
		value := args[i+1]
		i++
		// The initial -f usually declares input demuxer (e.g. concat).
		// Preserve that separately from the output container.
		if !safeMediaValue.MatchString(value) {
			continue
		}
		if key == "-s" && !regexp.MustCompile(`^\d{2,5}x\d{2,5}$`).MatchString(value) {
			continue
		}
		if dest == "container" && beforeInput {
			meta["input_format"] = value
			continue
		}
		if dest == "codec" {
			if meta["video_encoder"] == "" {
				meta["video_encoder"] = value
			}
			if meta["audio_encoder"] == "" {
				meta["audio_encoder"] = value
			}
			continue
		}
		meta[dest] = value
	}
	meta["inputs"] = strconv.Itoa(inputs)
	if hasVideoFilter {
		meta["video_filters"] = "yes"
	}
	if hasAudioFilter {
		meta["audio_filters"] = "yes"
	}
	encoder := meta["video_encoder"]
	if encoder == "" {
		encoder = meta["codec"]
	}
	if encoder == "copy" {
		meta["mode"] = "copy"
		meta["backend"] = "none"
	} else {
		switch {
		case strings.HasSuffix(encoder, "_nvenc"):
			meta["mode"] = "gpu"
			meta["backend"] = "nvenc"
		case strings.HasSuffix(encoder, "_videotoolbox"):
			meta["mode"] = "gpu"
			meta["backend"] = "videotoolbox"
		case strings.HasSuffix(encoder, "_qsv"):
			meta["mode"] = "gpu"
			meta["backend"] = "qsv"
		case strings.HasSuffix(encoder, "_amf"):
			meta["mode"] = "gpu"
			meta["backend"] = "amf"
		case strings.HasSuffix(encoder, "_vaapi"):
			meta["mode"] = "gpu"
			meta["backend"] = "vaapi"
		case strings.HasSuffix(encoder, "_vulkan"):
			meta["mode"] = "gpu"
			meta["backend"] = "vulkan"
		case encoder != "":
			meta["mode"] = "cpu"
			meta["backend"] = "software"
		case meta["container"] == "null":
			meta["mode"] = "decode"
			meta["backend"] = "unknown"
		default:
			meta["mode"] = "unknown"
			meta["backend"] = "unknown"
		}
	}
	if encoder != "" {
		meta["video_codec"] = shortCodec(encoder)
	}
	return meta
}

func processingLabel(meta map[string]string) string {
	codec := meta["video_codec"]
	switch meta["mode"] {
	case "gpu":
		backend := map[string]string{"nvenc": "NVIDIA NVENC", "videotoolbox": "Apple VideoToolbox", "qsv": "Intel QSV", "amf": "AMD AMF", "vaapi": "VAAPI", "vulkan": "Vulkan"}[meta["backend"]]
		if backend == "" {
			backend = meta["backend"]
		}
		if codec != "" {
			return "GPU · " + backend + " · " + codec
		}
		return "GPU · " + backend
	case "cpu":
		return "CPU · кодирование " + codec
	case "copy":
		return "Без перекодирования · копирование потоков"
	case "decode":
		return "Проверка/декодирование · без кодирования"
	case "probe":
		return "Анализ файла через FFprobe"
	default:
		return "FFmpeg · способ кодирования не определён"
	}
}

// FFmpegProgress builds validated structured values for a durable, rate-limited
// progress event. We never write arbitrary output keys or stderr to metadata.
func FFmpegProgress(tool string, args []string, kv map[string]string, elapsed time.Duration, pid int) Event {
	meta := DescribeFFmpegArgs(tool, args)
	if pid > 0 {
		meta["pid"] = strconv.Itoa(pid)
	}
	meta["elapsed_seconds"] = strconv.FormatInt(int64(elapsed.Seconds()), 10)
	for key, target := range map[string]string{
		"frame": "frames", "fps": "fps", "speed": "speed", "bitrate": "bitrate",
		"total_size": "output_bytes", "dup_frames": "duplicate_frames", "drop_frames": "dropped_frames", "out_time_us": "out_time_us",
	} {
		if v := kv[key]; safeNumericValue.MatchString(v) {
			meta[target] = v
		}
	}
	if v := kv["out_time_ms"]; meta["out_time_us"] == "" && safeNumericValue.MatchString(v) {
		meta["out_time_us"] = v
	}
	if v := kv["out_time"]; regexp.MustCompile(`^\d{2,5}:\d{2}:\d{2}(?:\.\d{1,6})?$`).MatchString(v) {
		meta["media_time"] = v
	}
	state := kv["progress"]
	if state != "end" {
		state = "continue"
	}
	meta["progress_state"] = state
	segments := []string{processingLabel(meta)}
	if media := meta["media_time"]; media != "" {
		segments = append(segments, "позиция "+media)
	} else if micro, err := strconv.ParseFloat(meta["out_time_us"], 64); err == nil && micro > 0 {
		seconds := int64(micro / 1e6)
		segments = append(segments, fmt.Sprintf("позиция %02d:%02d:%02d", seconds/3600, (seconds/60)%60, seconds%60))
	}
	if speed := meta["speed"]; speed != "" {
		segments = append(segments, "скорость "+speed)
	}
	if fps := meta["fps"]; fps != "" {
		segments = append(segments, fps+" FPS")
	}
	if state == "end" {
		segments = append(segments, "последний отчёт FFmpeg")
	}
	return Event{Tool: tool, Stage: "progress", Message: strings.Join(segments, " · "), Details: meta}
}
