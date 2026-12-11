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

// VerifyAppleCodecEnvelope checks the *declared* MP4 sample entry and codec
// capabilities used by the most interoperable Apple H.264/AAC playback path.
// It cannot emulate VideoToolbox or prove hardware-decoder compatibility.
// A clean FFmpeg decode is an independent, mandatory full-file check.
func VerifyAppleCodecEnvelope(ctx context.Context, filename string) error {
	probe, err := ffprobe()
	if err != nil {
		return errors.New("FFprobe необходим для контроля совместимости macOS")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,codec_tag_string,profile,level,pix_fmt,sample_rate", "-of", "json", filename)
	hideCommandWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("FFprobe MP4 codec: %w", err)
	}
	var parsed struct {
		Streams []struct {
			CodecType  string `json:"codec_type"`
			CodecName  string `json:"codec_name"`
			Tag        string `json:"codec_tag_string"`
			Profile    string `json:"profile"`
			Level      int    `json:"level"`
			PixFmt     string `json:"pix_fmt"`
			SampleRate string `json:"sample_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return err
	}
	video, audio := 0, 0
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			video++
			switch s.CodecName {
			case "h264":
				if s.Tag != "avc1" {
					return fmt.Errorf("QuickTime: требуется H.264 avc1 MP4, найден %s", s.Tag)
				}
				if s.PixFmt != "yuv420p" && s.PixFmt != "yuvj420p" {
					return fmt.Errorf("QuickTime: H.264 с %s требует совместимого перекодирования в yuv420p", s.PixFmt)
				}
				switch strings.ToLower(s.Profile) {
				case "constrained baseline", "baseline", "main", "high":
				default:
					return fmt.Errorf("QuickTime: неподходящий профиль H.264 %s", s.Profile)
				}
			case "hevc":
				// Only hvc1 is consistently recognized by QuickTime/Finder;
				// HEVC hardware capability still depends on the Mac model.
				if s.Tag != "hvc1" {
					return fmt.Errorf("QuickTime: HEVC должен иметь tag hvc1, найден %s", s.Tag)
				}
			default:
				return fmt.Errorf("QuickTime: видеокодек %s без проверенного профиля совместимости", s.CodecName)
			}
		case "audio":
			audio++
			if s.CodecName != "aac" {
				return fmt.Errorf("QuickTime: аудиокодек %s требует преобразования в AAC", s.CodecName)
			}
		}
	}
	if video != 1 || audio > 1 {
		return fmt.Errorf("QuickTime: ожидается один видеотрек и не более одного аудиотрека, найдено %d/%d", video, audio)
	}
	return nil
}
