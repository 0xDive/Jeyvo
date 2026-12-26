package app

import (
	"cmp"
	"context"
	"errors"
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

func encodeJoinedMP4(ctx context.Context, paths []string, target string, settings Settings, cache *videoCapabilitiesCache, report func(string)) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var caps VideoCapabilities
	if cache != nil {
		caps = cache.get(ctx, false)
	} else {
		caps = probeVideoCapabilities(ctx)
	}
	return tryJoinEncoders(ctx, settings, caps, report, func(ctx context.Context, encoder string) (int64, error) {
		return mediaprocess.MergePartsWithFFmpeg(ctx, paths, target, encoder)
	})
}

// Automatic MP4 recovery always targets H.264. An advertised FFmpeg
// encoder can still fail at runtime (driver, device or session limit).
func tryJoinEncoders(ctx context.Context, settings Settings, caps VideoCapabilities, report func(string), run func(context.Context, string) (int64, error)) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	settings.VideoMode = VideoH264
	settings.GPUBackend = cmp.Or(settings.GPUBackend, "auto")
	backend, gpuErr := chooseGPU(settings, caps)
	if gpuErr == nil {
		encoder, err := configuredGPUEncoder(settings, backend)
		if err != nil {
			return 0, err
		}
		report("Объединение в H.264 на GPU (" + encoder + ")")
		gpuCtx := withEncodeOptions(ctx, encodeOptions{Profile: settings.EncodeProfile, HardwareDecode: settings.HardwareDecode})
		size, err := run(gpuCtx, encoder)
		if err == nil {
			return size, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if !errors.Is(err, mediaprocess.ErrJoinEncoder) {
			return 0, err
		}
		gpuErr = err
		report("Ошибка GPU (" + encoder + "), объединение в H.264 на CPU (libx264)")
	} else {
		report("GPU недоступен, объединение в H.264 на CPU (libx264)")
	}
	cpuCtx := withEncodeOptions(ctx, encodeOptions{Profile: settings.EncodeProfile})
	size, err := run(cpuCtx, "libx264")
	if err != nil {
		return 0, errors.Join(gpuErr, err)
	}
	return size, nil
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
