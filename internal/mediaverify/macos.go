package mediaverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// MacCompatibility is a *metadata preflight*, not a VideoToolbox playback test.
// Even parameters_ok cannot rule out corrupt reference frames or QuickTime bugs.
type MacCompatibility struct {
	Status       string   `json:"status"` // parameters_ok, remux_suggested, recode_suggested
	VideoCodec   string   `json:"video_codec"`
	VideoProfile string   `json:"video_profile,omitempty"`
	PixelFormat  string   `json:"pixel_format,omitempty"`
	CodecTag     string   `json:"codec_tag,omitempty"`
	Width        int      `json:"width,omitempty"`
	Height       int      `json:"height,omitempty"`
	AudioCodec   string   `json:"audio_codec,omitempty"`
	Reasons      []string `json:"reasons"`
	Caveat       string   `json:"caveat"`
}

type macProbeStream struct {
	CodecType string `json:"codec_type"`
	CodecName string `json:"codec_name"`
	Profile   string `json:"profile"`
	PixFmt    string `json:"pix_fmt"`
	CodecTag  string `json:"codec_tag_string"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

func macAnalyzeStreams(streams []macProbeStream) (MacCompatibility, error) {
	result := MacCompatibility{
		Status:  "parameters_ok",
		Reasons: []string{},
		Caveat:  "Это проверка параметров FFprobe, а не декодирование Apple VideoToolbox. Даже обычный H.264/AAC может давать зелёные блоки в QuickTime; для проверки результата откройте его на Mac.",
	}
	videoSeen, audioSeen := false, false
	needsRemux, needsRecode := false, false
	for _, stream := range streams {
		switch stream.CodecType {
		case "video":
			if videoSeen {
				continue
			}
			videoSeen = true
			result.VideoCodec, result.VideoProfile = stream.CodecName, stream.Profile
			result.PixelFormat, result.CodecTag = stream.PixFmt, stream.CodecTag
			result.Width, result.Height = stream.Width, stream.Height
			if stream.CodecName != "h264" {
				needsRecode = true
				result.Reasons = append(result.Reasons, "Для предсказуемой совместимости с QuickTime рекомендуем H.264 в MP4")
			} else {
				if stream.PixFmt != "yuv420p" && stream.PixFmt != "yuvj420p" {
					needsRecode = true
					result.Reasons = append(result.Reasons, "Формат пикселей "+stream.PixFmt+" может не поддерживаться аппаратным декодером Apple (нужен 8-bit 4:2:0)")
				}
				p := strings.ToLower(stream.Profile)
				if strings.Contains(p, "10") || strings.Contains(p, "4:2:2") || strings.Contains(p, "4:4:4") {
					needsRecode = true
					result.Reasons = append(result.Reasons, "Профиль H.264 "+stream.Profile+" не является обычным 8-битным профилем QuickTime")
				}
				if stream.CodecTag != "avc1" && stream.CodecTag != "avc3" {
					needsRemux = true
					result.Reasons = append(result.Reasons, "Необычная маркировка видеодорожки "+stream.CodecTag+"; перепаковка MP4 может помочь")
				}
			}
		case "audio":
			if audioSeen {
				continue
			}
			audioSeen = true
			result.AudioCodec = stream.CodecName
			if stream.CodecName != "aac" && stream.CodecName != "alac" {
				needsRecode = true
				result.Reasons = append(result.Reasons, "Аудиокодек "+stream.CodecName+" может не поддерживаться QuickTime; целевой вариант использует AAC")
			}
		}
	}
	if !videoSeen {
		return result, errors.New("FFprobe не обнаружил видеодорожку")
	}
	if needsRecode {
		result.Status = "recode_suggested"
	} else if needsRemux {
		result.Status = "remux_suggested"
	}
	if len(result.Reasons) == 0 {
		result.Reasons = append(result.Reasons, "Кодеки и пиксельный формат выглядят типичными для QuickTime. Причину зелёных блоков по метаданным определить нельзя")
	}
	return result, nil
}

// InspectMacCompatibility reads only metadata. Full FFmpeg decoding and
// optional H.264 re-encoding are deliberately separate, queued operations.
func InspectMacCompatibility(ctx context.Context, path string) (MacCompatibility, error) {
	var empty MacCompatibility
	if err := Native(path); err != nil {
		return empty, fmt.Errorf("контейнер MP4/MOV: %w", err)
	}
	binary, err := ffprobe()
	if err != nil {
		return empty, errors.New("для проверки совместимости нужен FFprobe")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-v", "error", "-show_entries", "stream=codec_type,codec_name,profile,pix_fmt,codec_tag_string,width,height", "-of", "json", "-i", path)
	hideCommandWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		return empty, fmt.Errorf("FFprobe не смог прочитать поток: %w", err)
	}
	if len(output) > 512*1024 {
		return empty, errors.New("слишком много дорожек в медиаконтейнере")
	}
	var probe struct {
		Streams []macProbeStream `json:"streams"`
	}
	if err := json.Unmarshal(output, &probe); err != nil {
		return empty, fmt.Errorf("некорректные данные FFprobe: %w", err)
	}
	return macAnalyzeStreams(probe.Streams)
}
