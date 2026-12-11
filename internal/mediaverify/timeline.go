package mediaverify

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os/exec"
	"strconv"
	"time"
)

// Timeline reads the MP4/MOV/TS container duration without decoding the video.
// It is metadata, not proof that every frame can be decoded. In particular,
// recordings with damaged PTS/DTS may have inconsistent stream durations.
type Timeline struct {
	DurationSeconds float64 `json:"duration_seconds"`
	FormatSeconds   float64 `json:"format_seconds,omitempty"`
	VideoSeconds    float64 `json:"video_seconds,omitempty"`
	Disagreement    bool    `json:"disagreement,omitempty"`
}

func durationNumber(value string) float64 {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n > 7*24*3600 {
		return 0
	}
	return n
}

func ProbeTimeline(ctx context.Context, path string) (Timeline, error) {
	binary, err := ffprobe()
	if err != nil {
		return Timeline{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-v", "error", "-show_entries", "format=duration:stream=codec_type,duration", "-of", "json", path)
	hideCommandWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return Timeline{}, err
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return Timeline{}, err
	}
	timeline := Timeline{FormatSeconds: durationNumber(parsed.Format.Duration)}
	for _, s := range parsed.Streams {
		if s.CodecType == "video" && timeline.VideoSeconds == 0 {
			timeline.VideoSeconds = durationNumber(s.Duration)
		}
	}
	// The video-track duration better describes the seekable picture timeline
	// when an audio track contains long silences or timestamp gaps. Keep both
	// lengths so the player can warn rather than asserting either is verified.
	timeline.DurationSeconds = timeline.VideoSeconds
	if timeline.DurationSeconds == 0 {
		timeline.DurationSeconds = timeline.FormatSeconds
	}
	if timeline.DurationSeconds == 0 {
		return Timeline{}, errors.New("FFprobe не определил длительность видео")
	}
	if timeline.FormatSeconds > 0 && timeline.VideoSeconds > 0 {
		diff := math.Abs(timeline.FormatSeconds - timeline.VideoSeconds)
		timeline.Disagreement = diff > math.Max(5, math.Min(timeline.FormatSeconds, timeline.VideoSeconds)*.03)
	}
	return timeline, nil
}
