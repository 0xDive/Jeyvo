package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
)

// diagnoseCaptureParts is intentionally best-effort: it never modifies
// originals, runs only after a failed finalization, and bounds total work.
// Each recorded MP4 fragment may depend on its init segment, so a failed
// standalone probe is a clue, not proof that the bytes are irrecoverable.
func diagnoseCaptureParts(ctx context.Context, paths []string) string {
	probe, _ := ffmpeg.FindProbe()
	if probe == "" {
		return "FFprobe не найден: проверьте JEYVO_FFPROBE или PATH"
	}
	if len(paths) == 0 {
		return "нет исходных частей"
	}
	diagnosticCtx, diagnosticCancel := context.WithTimeout(ctx, 30*time.Second)
	defer diagnosticCancel()
	const maxParts = 12
	limit := len(paths)
	if limit > maxParts {
		limit = maxParts
	}
	statuses := make([]string, 0, limit+1)
	signatures := make(map[string]int)
	for i := 0; i < limit; i++ {
		if diagnosticCtx.Err() != nil {
			statuses = append(statuses, "диагностика остановлена по тайм-ауту или отмене")
			break
		}
		partCtx, cancel := context.WithTimeout(diagnosticCtx, 6*time.Second)
		result, err := backgroundCommandContext(partCtx, probe,
			"-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height,profile:format=duration",
			"-of", "json", paths[i]).CombinedOutput()
		cancel()
		name := filepath.Base(paths[i])
		if err != nil {
			detail := strings.Join(strings.Fields(string(result)), " ")
			if len([]rune(detail)) > 240 {
				detail = string([]rune(detail)[len([]rune(detail))-240:])
			}
			if detail == "" {
				detail = "нет диагностического вывода"
			}
			statuses = append(statuses, fmt.Sprintf("%s: FFprobe %v (%s)", name, err, detail))
			continue
		}
		var payload struct {
			Streams []struct {
				CodecType string `json:"codec_type"`
				CodecName string `json:"codec_name"`
				Profile   string `json:"profile"`
				Width     int    `json:"width"`
				Height    int    `json:"height"`
			} `json:"streams"`
		}
		if err := json.Unmarshal(result, &payload); err != nil {
			statuses = append(statuses, fmt.Sprintf("%s: неверный JSON FFprobe: %v", name, err))
			continue
		}
		var descriptors []string
		hasVideo := false
		for _, track := range payload.Streams {
			if track.CodecType == "video" {
				hasVideo = true
				descriptors = append(descriptors, fmt.Sprintf("%s %s %dx%d %s", track.CodecType, track.CodecName, track.Width, track.Height, track.Profile))
			} else if track.CodecType == "audio" {
				descriptors = append(descriptors, "audio "+track.CodecName)
			}
		}
		if !hasVideo {
			statuses = append(statuses, name+": FFprobe не обнаружил видео (для fMP4 может требоваться init)")
		} else {
			signature := strings.Join(descriptors, ",")
			signatures[signature]++
			statuses = append(statuses, name+": "+signature)
		}
	}
	if len(signatures) > 1 {
		statuses = append(statuses, "параметры дорожек различаются: копирование в один MP4 может быть несовместимо")
	}
	if len(paths) > limit {
		statuses = append(statuses, fmt.Sprintf("показаны первые %d из %d частей", limit, len(paths)))
	}
	return strings.Join(statuses, "; ")
}
