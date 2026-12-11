package ffmpeg

import (
	"context"
	"fmt"
	"strings"
)

// Encoding profiles only affect deliberate lossy encoding. Stream copy never
// depends on a profile and always preserves the original compressed frames.
const (
	EncodeFast     = "fast"
	EncodeBalanced = "balanced"
	EncodeQuality  = "quality"
)

type EncodeOptions struct {
	Profile        string
	HardwareDecode bool
}
type encodeOptionsKey struct{}

func ValidEncodeProfile(profile string) bool {
	return profile == "" || profile == EncodeFast || profile == EncodeBalanced || profile == EncodeQuality
}
func NormalizedEncodeProfile(profile string) string {
	if profile == "" {
		return EncodeBalanced
	}
	return profile
}
func WithEncodeOptions(ctx context.Context, options EncodeOptions) context.Context {
	return context.WithValue(ctx, encodeOptionsKey{}, options)
}
func EncodingOptions(ctx context.Context) EncodeOptions {
	if opts, ok := ctx.Value(encodeOptionsKey{}).(EncodeOptions); ok {
		opts.Profile = NormalizedEncodeProfile(opts.Profile)
		return opts
	}
	return EncodeOptions{Profile: EncodeBalanced}
}

func EncoderQualityArgs(encoder, profile string) ([]string, error) {
	if !ValidEncodeProfile(profile) {
		return nil, fmt.Errorf("неизвестный профиль кодирования %q", profile)
	}
	switch NormalizedEncodeProfile(profile) {
	case EncodeFast:
		switch {
		case strings.HasSuffix(encoder, "_nvenc"):
			return []string{"-preset", "p2", "-rc", "vbr", "-cq", "22", "-b:v", "0"}, nil
		case strings.HasSuffix(encoder, "_videotoolbox"):
			return []string{"-allow_sw", "0", "-b:v", "8000000"}, nil
		case encoder == "libx264":
			return []string{"-preset", "veryfast", "-crf", "21"}, nil
		}
	case EncodeBalanced:
		switch {
		case strings.HasSuffix(encoder, "_nvenc"):
			return []string{"-preset", "p4", "-rc", "vbr", "-cq", "19", "-b:v", "0"}, nil
		case strings.HasSuffix(encoder, "_videotoolbox"):
			return []string{"-allow_sw", "0", "-b:v", "12000000"}, nil
		case encoder == "libx264":
			return []string{"-preset", "medium", "-crf", "18"}, nil
		}
	case EncodeQuality:
		switch {
		case strings.HasSuffix(encoder, "_nvenc"):
			return []string{"-preset", "p6", "-rc", "vbr", "-cq", "17", "-b:v", "0"}, nil
		case strings.HasSuffix(encoder, "_videotoolbox"):
			return []string{"-allow_sw", "0", "-b:v", "16000000"}, nil
		case encoder == "libx264":
			return []string{"-preset", "slow", "-crf", "17"}, nil
		}
	}
	return nil, fmt.Errorf("неподдерживаемый энкодер %q", encoder)
}
