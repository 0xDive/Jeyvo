package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	ffmpegtools "github.com/0xDive/jeyvo/internal/ffmpeg"
)

// VideoProcessing is deliberately separate from the native remuxer. GPU
// encoders are only used if the user explicitly requests re-encoding.
// Neither NVENC nor VideoToolbox can accelerate a no-reencode TS -> MP4 remux.
const (
	VideoCopy = "copy"
	VideoH264 = "h264"
	VideoHEVC = "hevc"
)

type VideoCapabilities struct {
	FFmpegPresent   bool   `json:"ffmpeg_present"`
	FFmpegPath      string `json:"ffmpeg_path,omitempty"`
	FFmpegSource    string `json:"ffmpeg_source"`
	FFprobePresent  bool   `json:"ffprobe_present"`
	FFprobePath     string `json:"ffprobe_path,omitempty"`
	FFprobeSource   string `json:"ffprobe_source"`
	NVENCH264       bool   `json:"nvenc_h264"`
	NVENCHEVC       bool   `json:"nvenc_hevc"`
	VideoToolbox264 bool   `json:"videotoolbox_h264"`
	VideoToolbox265 bool   `json:"videotoolbox_hevc"`
	OS              string `json:"os"`
	Note            string `json:"note"`
}

func probeVideoCapabilities(ctx context.Context) VideoCapabilities {
	out := VideoCapabilities{OS: runtime.GOOS, Note: "Список энкодеров FFmpeg не гарантирует наличие совместимого GPU и драйвера. Проверка происходит при обработке."}
	if probe, err := ffmpegtools.FindProbe(); err == nil {
		out.FFprobePresent, out.FFprobePath = true, probe
		out.FFprobeSource = ffmpegtools.Source(probe, "JEYVO_FFPROBE")
	} else {
		out.FFprobeSource = "missing"
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		out.FFmpegSource = "missing"
		return out
	}
	out.FFmpegPresent, out.FFmpegPath = true, ffmpeg
	out.FFmpegSource = ffmpegtools.Source(ffmpeg, "JEYVO_FFMPEG")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := backgroundCommandContext(ctx, ffmpeg, "-hide_banner", "-encoders").CombinedOutput()
	if err != nil {
		return out
	}
	encoders := parseEncoders(string(data))
	out.NVENCH264 = encoders["h264_nvenc"]
	out.NVENCHEVC = encoders["hevc_nvenc"]
	out.VideoToolbox264 = encoders["h264_videotoolbox"] && runtime.GOOS == "darwin"
	out.VideoToolbox265 = encoders["hevc_videotoolbox"] && runtime.GOOS == "darwin"
	return out
}

func parseEncoders(data string) map[string]bool {
	result := map[string]bool{}
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.Contains(fields[0], "V") {
			continue
		}
		// FFmpeg encoder listing includes a capability flags field then name.
		result[fields[1]] = true
	}
	return result
}

func chooseGPU(settings Settings, caps VideoCapabilities) (string, error) {
	if settings.VideoMode == VideoCopy || settings.VideoMode == "" {
		return "copy", nil
	}
	wantHEVC := settings.VideoMode == VideoHEVC
	supports := func(driver string) bool {
		if driver == "nvenc" {
			if wantHEVC {
				return caps.NVENCHEVC
			}
			return caps.NVENCH264
		}
		if driver == "videotoolbox" {
			if wantHEVC {
				return caps.VideoToolbox265
			}
			return caps.VideoToolbox264
		}
		return false
	}
	if !caps.FFmpegPresent {
		return "", errors.New("для кодирования на GPU требуется FFmpeg с поддержкой NVENC/VideoToolbox; исходный TS сохранён")
	}
	backend := settings.GPUBackend
	if backend == "auto" {
		if runtime.GOOS == "darwin" && supports("videotoolbox") {
			return "videotoolbox", nil
		}
		if supports("nvenc") {
			return "nvenc", nil
		}
		return "", errors.New("FFmpeg не содержит аппаратный энкодер для выбранного кодека; TS сохранён")
	}
	if backend == "videotoolbox" && runtime.GOOS != "darwin" {
		return "", errors.New("VideoToolbox доступен только в macOS")
	}
	if !supports(backend) {
		return "", fmt.Errorf("FFmpeg не поддерживает %s для кодека %s; TS сохранён", backend, settings.VideoMode)
	}
	return backend, nil
}

func ffmpegGPUArgs(settings Settings, backend, input, output string) []string {
	args := []string{"-hide_banner", "-nostdin", "-y", "-loglevel", "error", "-progress", "pipe:1", "-nostats"}
	if backend == "nvenc" {
		args = append(args, "-hwaccel", "cuda", "-hwaccel_output_format", "cuda")
	} else if backend == "videotoolbox" {
		args = append(args, "-hwaccel", "videotoolbox")
	}
	args = append(args, "-i", input, "-map", "0:v:0", "-map", "0:a?", "-c:a", "copy", "-sn", "-dn")
	codec := settings.VideoMode
	if backend == "nvenc" {
		if codec == VideoH264 {
			args = append(args, "-c:v", "h264_nvenc")
		} else {
			args = append(args, "-c:v", "hevc_nvenc")
		}
		preset, _ := encoderQualityArgs(map[bool]string{true: "h264_nvenc", false: "hevc_nvenc"}[codec == VideoH264], settings.EncodeProfile)
		args = append(args, preset...)
	} else {
		if codec == VideoH264 {
			args = append(args, "-c:v", "h264_videotoolbox")
		} else {
			args = append(args, "-c:v", "hevc_videotoolbox")
		}
		// allow_sw=0 prevents silently falling back to a CPU software encoder.
		preset, _ := encoderQualityArgs(map[bool]string{true: "h264_videotoolbox", false: "hevc_videotoolbox"}[codec == VideoH264], settings.EncodeProfile)
		args = append(args, preset...)
	}
	if codec == VideoHEVC {
		args = append(args, "-tag:v", "hvc1")
	}
	args = append(args, "-movflags", "+faststart", "-f", settings.OutputContainer, output)
	return args
}

func transcodeGPU(ctx context.Context, source, target string, settings Settings) (int64, string, error) {
	return transcodeGPUCached(ctx, source, target, settings, nil)
}

func transcodeGPUCached(ctx context.Context, source, target string, settings Settings, cache *videoCapabilitiesCache) (int64, string, error) {
	var caps VideoCapabilities
	if cache != nil {
		caps = cache.get(ctx, false)
	} else {
		caps = probeVideoCapabilities(ctx)
	}
	backend, err := chooseGPU(settings, caps)
	if err != nil {
		return 0, "", err
	}
	if backend == "copy" {
		return 0, "", errors.New("нет необходимости в перекодировании")
	}
	// Keep the TS until the newly encoded file has been fully written AND its
	// path committed to the history. The caller removes the TS afterwards.
	// The temporary file is deliberately in the same directory for rename.
	ext := filepath.Ext(target)
	temp := strings.TrimSuffix(target, ext) + ".encoding" + ext
	if _, err := os.Stat(target); err == nil {
		return 0, backend, fmt.Errorf("готовый файл уже существует: %s", target)
	}
	if _, err := os.Stat(temp); err == nil {
		return 0, backend, fmt.Errorf("временный файл уже существует: %s", temp)
	}
	defer os.Remove(temp)
	cmd := backgroundCommandContext(ctx, caps.FFmpegPath, ffmpegGPUArgs(settings, backend, source, temp)...)
	cmd.WaitDelay = 4 * time.Second
	output, err := runFFmpeg(ctx, cmd)
	if err != nil {
		message := strings.TrimSpace(output)
		if len(message) > 800 {
			message = message[len(message)-800:]
		}
		return 0, backend, fmt.Errorf("кодирование %s не удалось: %w: %s (TS сохранён)", backend, err, message)
	}
	info, err := os.Stat(temp)
	if err != nil || info.Size() == 0 {
		return 0, backend, errors.New("FFmpeg не создал готовый видеофайл; TS сохранён")
	}
	if err := os.Rename(temp, target); err != nil {
		return 0, backend, fmt.Errorf("не удалось завершить файл: %w", err)
	}
	return info.Size(), backend, nil
}
