package app

import (
	"context"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/media"
)

// The application controls recording lifecycle and persistence; the media
// package only processes local files. No encoding dependencies are linked.
func remuxTS(source, target, container string) (int64, error) {
	return media.RemuxTS(source, target, container)
}

func remuxTSInputs(sources []string, target, container string) (int64, error) {
	return remuxTSInputsContext(context.Background(), sources, target, container)
}
func remuxTSInputsContext(ctx context.Context, sources []string, target, container string) (int64, error) {
	return media.RemuxTSInputsContext(ctx, sources, target, container)
}
func remuxTSInputsProgress(ctx context.Context, sources []string, target, container string, progress media.ByteProgress) (int64, error) {
	return media.RemuxTSInputsProgressContext(ctx, sources, target, container, progress)
}

func joinFragmentedMP4Context(ctx context.Context, sources []string, target string) (int64, error) {
	return media.JoinFragmentedMP4Context(ctx, sources, target)
}
func joinFragmentedMP4Progress(ctx context.Context, sources []string, target string, progress media.ByteProgress) (int64, error) {
	return media.JoinFragmentedMP4ProgressContext(ctx, sources, target, progress)
}

func outputPathFor(source, container string) string {
	return source[:len(source)-len(filepath.Ext(source))] + "." + container
}
