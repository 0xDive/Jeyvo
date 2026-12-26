package app

import (
	"context"
	"errors"

	"github.com/0xDive/jeyvo/internal/mediadiag"
)

func repairSettings(ctx context.Context) Settings {
	opts := encodingOptions(ctx)
	return Settings{EncodeProfile: opts.Profile, HardwareDecode: opts.HardwareDecode}
}

func repairDecision(ctx context.Context) func(string) {
	return func(stage string) {
		mediadiag.Emit(ctx, mediadiag.Event{Tool: "ffmpeg", Stage: "decision", Message: stage})
	}
}

func retryEncoding(ctx context.Context, paths []string, target string, copyErr error) (int64, bool, error) {
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}
	if !errors.Is(copyErr, errJoinNeedsEncoding) {
		return 0, false, copyErr
	}
	size, err := encodeJoinedMP4(ctx, paths, target, repairSettings(ctx), nil, repairDecision(ctx))
	if err != nil {
		return 0, false, errors.Join(copyErr, err)
	}
	return verifyEncodedMovie(ctx, paths, target, size)
}
