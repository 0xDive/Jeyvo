package app

import (
	"context"
	"os/exec"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
)

// The app coordinates jobs; FFmpeg resolution, encoding profiles and
// progress parsing belong to the media-tool adapter package.
type Progress = ffmpeg.Progress
type progressSink = ffmpeg.Sink
type encodeOptions = ffmpeg.EncodeOptions

const (
	EncodeFast     = ffmpeg.EncodeFast
	EncodeBalanced = ffmpeg.EncodeBalanced
	EncodeQuality  = ffmpeg.EncodeQuality
)

var errFFmpegTimelineExceeded = ffmpeg.ErrTimelineExceeded

func locateFFmpeg() (string, error)                   { return ffmpeg.Find() }
func locateFFprobeForMux(path string) (string, error) { return ffmpeg.FindProbeFor(path) }
func ffmpegTimelineViolation(ctx context.Context, kv map[string]string) error {
	return ffmpeg.TimelineViolation(ctx, kv)
}
func withFFmpegTimelineGuard(ctx context.Context, expectedSeconds float64) context.Context {
	return ffmpeg.WithTimelineGuard(ctx, expectedSeconds)
}
func withFFmpegProgress(ctx context.Context, total float64, cb func(Progress)) context.Context {
	return ffmpeg.WithProgress(ctx, total, cb)
}
func progressReporter(ctx context.Context) (progressSink, bool) { return ffmpeg.Reporter(ctx) }
func parseFFmpegProgress(kv map[string]string, total float64) Progress {
	return ffmpeg.ParseProgress(kv, total)
}
func emitFFmpegProgress(ctx context.Context, kv map[string]string, args ...map[string]string) {
	ffmpeg.EmitProgress(ctx, kv, args...)
}
func runFFmpeg(ctx context.Context, cmd *exec.Cmd) (string, error) { return ffmpeg.Run(ctx, cmd) }
func fatalCopyMuxWarning(output string) string                     { return ffmpeg.FatalCopyMuxWarning(output) }
func validEncodeProfile(profile string) bool                       { return ffmpeg.ValidEncodeProfile(profile) }
func normalizedEncodeProfile(profile string) string                { return ffmpeg.NormalizedEncodeProfile(profile) }
func withEncodeOptions(ctx context.Context, opt encodeOptions) context.Context {
	return ffmpeg.WithEncodeOptions(ctx, opt)
}
func encodingOptions(ctx context.Context) encodeOptions { return ffmpeg.EncodingOptions(ctx) }
func encoderQualityArgs(encoder, profile string) ([]string, error) {
	return ffmpeg.EncoderQualityArgs(encoder, profile)
}
