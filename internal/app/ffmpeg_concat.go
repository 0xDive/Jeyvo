package app

import (
	"context"
	"fmt"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

// configuredGPUEncoder returns an explicit encoder, and never a software
// fallback. FFmpeg and hardware availability are checked by the transcoder.
func configuredGPUEncoder(settings Settings, backend string) (string, error) {
	switch backend {
	case "nvenc":
		if settings.VideoMode == VideoHEVC {
			return "hevc_nvenc", nil
		}
		if settings.VideoMode == VideoH264 {
			return "h264_nvenc", nil
		}
	case "videotoolbox":
		if settings.VideoMode == VideoHEVC {
			return "hevc_videotoolbox", nil
		}
		if settings.VideoMode == VideoH264 {
			return "h264_videotoolbox", nil
		}
	}
	return "", fmt.Errorf("неподдерживаемый GPU-режим: %s/%s", backend, settings.VideoMode)
}

// mergePartsWithConfiguredGPU is an opt-in recovery path for live recordings.
// Never select libx264 on behalf of the user, even when no GPU is available.
func mergePartsWithConfiguredGPU(ctx context.Context, sources []string, target string, settings Settings) (int64, error) {
	return mergePartsWithConfiguredGPUCached(ctx, sources, target, settings, nil)
}

func mergePartsWithConfiguredGPUCached(ctx context.Context, sources []string, target string, settings Settings, cache *videoCapabilitiesCache) (int64, error) {
	var caps VideoCapabilities
	if cache != nil {
		caps = cache.get(ctx, false)
	} else {
		caps = probeVideoCapabilities(ctx)
	}
	backend, err := chooseGPU(settings, caps)
	if err != nil {
		return 0, err
	}
	encoder, err := configuredGPUEncoder(settings, backend)
	if err != nil {
		return 0, err
	}
	ctx = withEncodeOptions(ctx, encodeOptions{Profile: settings.EncodeProfile, HardwareDecode: settings.HardwareDecode})
	return mediaprocess.MergePartsWithFFmpeg(ctx, sources, target, encoder)
}
