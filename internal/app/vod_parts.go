package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// Give each uninterrupted range its own demuxer so a timestamp reset at
// a missing segment cannot stretch the output to the original wall clock.
func joinVODRanges(ctx context.Context, stage, dest string, cp vodSegmentCheckpoint, settings Settings, cache *videoCapabilitiesCache, onEncode func(string)) (Part, mediaverify.Result, error) {
	var empty mediaverify.Result
	if err := ensureRemuxFreeSpace([]string{stage}, dest, settings.MinFreeGB); err != nil {
		return Part{}, empty, err
	}
	source, err := os.Open(stage)
	if err != nil {
		return Part{}, empty, err
	}
	defer source.Close()
	st, err := source.Stat()
	if err != nil {
		return Part{}, empty, err
	}
	if !st.Mode().IsRegular() || st.Size() != cp.Bytes || cp.Format != "ts" || len(cp.Cuts) == 0 {
		return Part{}, empty, errors.New("неверная контрольная точка TS")
	}
	dir, err := os.MkdirTemp(filepath.Dir(dest), ".jeyvo-join-*")
	if err != nil {
		return Part{}, empty, err
	}
	defer os.RemoveAll(dir)
	var paths []string
	var start int64
	for i, end := range append(cp.Cuts, cp.Bytes) {
		if end <= start || end > cp.Bytes || end%188 != 0 {
			return Part{}, empty, errors.New("неверная граница TS")
		}
		input := filepath.Join(dir, fmt.Sprintf("%06d.ts", i))
		if err := writeVODRange(ctx, source, start, end, input); err != nil {
			return Part{}, empty, err
		}
		paths = append(paths, input)
		start = end
	}
	if err := ensureRemuxFreeSpace(paths, dest, settings.MinFreeGB); err != nil {
		return Part{}, empty, err
	}
	target := filepath.Join(dir, "joined.mp4")
	var size int64
	if _, findErr := locateFFmpeg(); findErr == nil {
		size, err = remuxWithFFmpegCopy(ctx, paths, target, "mp4")
		if errors.Is(err, errJoinNeedsEncoding) && !settings.DisableJoinEncode && ctx.Err() == nil {
			size, err = encodeJoinedMP4(ctx, paths, target, settings, cache, onEncode)
		}
	} else {
		size, err = remuxTSInputsProgress(ctx, paths, target, "mp4", nil)
	}
	if err != nil {
		return Part{}, empty, err
	}
	vr, err := verifyNativeImportedMP4(ctx, target)
	if err != nil {
		return Part{}, empty, err
	}
	if err := mediaverify.VerifyAssembledDuration(ctx, paths, vr.DurationSeconds); err != nil {
		return Part{}, empty, err
	}
	if err := ctx.Err(); err != nil {
		return Part{}, empty, err
	}
	if err := os.Link(target, dest); err != nil {
		if err := postprocess.PublishRepairRename(target, dest); err != nil {
			return Part{}, empty, err
		}
	}
	return Part{Path: dest, Bytes: size, Duration: vr.DurationSeconds}, vr, nil
}

// Keep the original TS intact. Only one range needs temporary disk space.
func assembleVODParts(ctx context.Context, stage, dest string, cp vodSegmentCheckpoint) ([]Part, mediaverify.Result, error) {
	var result mediaverify.Result
	source, err := os.Open(stage)
	if err != nil {
		return nil, result, err
	}
	defer source.Close()
	st, err := source.Stat()
	if err != nil {
		return nil, result, err
	}
	if !st.Mode().IsRegular() || st.Size() != cp.Bytes || cp.Format != "ts" {
		return nil, result, errors.New("исходный TS не совпадает с контрольной точкой")
	}
	var files []Part
	var start int64
	for i, end := range append(cp.Cuts, cp.Bytes) {
		if end <= start || end > cp.Bytes || end%188 != 0 {
			return nil, result, errors.New("неверная граница TS в контрольной точке")
		}
		path := fmt.Sprintf("%s.part%03d.mp4", strings.TrimSuffix(dest, ".mp4"), i+1)
		size, vr, err := assembleVODRange(ctx, source, start, end, path)
		if err != nil {
			return nil, result, fmt.Errorf("часть %d, байты %d–%d: %w", i+1, start, end, err)
		}
		files = append(files, Part{Path: path, Bytes: size, Duration: vr.DurationSeconds})
		if i == 0 {
			result = vr
		} else {
			result.DurationSeconds += vr.DurationSeconds
			if vr.Status != "verified" {
				result.Status = vr.Status
				result.Warning = vr.Warning
			}
			if result.Width != vr.Width || result.Height != vr.Height {
				result.Width = 0
				result.Height = 0
			}
		}
		start = end
	}
	return files, result, nil
}

func assembleVODRange(ctx context.Context, source *os.File, start, end int64, path string) (int64, mediaverify.Result, error) {
	var empty mediaverify.Result
	if err := ctx.Err(); err != nil {
		return 0, empty, err
	}
	// As in the single-file path, reverify completed job-specific outputs
	// after interruption. Never replace an existing file or follow a symlink.
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return 0, empty, errors.New("небезопасный тип файла части")
		}
		vr, err := verifyNativeImportedMP4(ctx, path)
		return st.Size(), vr, err
	} else if !os.IsNotExist(err) {
		return 0, empty, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".jeyvo-range-*")
	if err != nil {
		return 0, empty, err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "range.ts")
	output := filepath.Join(dir, "range.mp4")
	if err = writeVODRange(ctx, source, start, end, input); err != nil {
		return 0, empty, err
	}
	var size int64
	if _, e := locateFFmpeg(); e == nil {
		size, err = remuxWithFFmpegCopy(ctx, []string{input}, output, "mp4")
	} else {
		size, err = remuxTSInputsProgress(ctx, []string{input}, output, "mp4", nil)
	}
	if err != nil {
		return 0, empty, err
	}
	vr, err := verifyNativeImportedMP4(ctx, output)
	if err != nil {
		return 0, empty, err
	}
	if err = os.Rename(output, path); err != nil {
		return 0, empty, err
	}
	return size, vr, nil
}

func writeVODRange(ctx context.Context, source *os.File, start, end int64, input string) error {
	f, err := os.Create(input)
	if err != nil {
		return err
	}
	reader := io.NewSectionReader(source, start, end-start)
	check := ffmpeg.ResourceLimits(ctx).CheckSpace
	for start < end && err == nil {
		if check != nil {
			if err = check(filepath.Dir(input)); err != nil {
				break
			}
		}
		if err = ctx.Err(); err != nil {
			break
		}
		var n int64
		n, err = io.CopyN(f, reader, min(end-start, 8<<20))
		start += n
	}
	return errors.Join(err, f.Close())
}
