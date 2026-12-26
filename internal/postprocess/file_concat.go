package postprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
)

// Concatenate joins already encoded parts without transcoding. The resulting
// file is published only after every input has been copied and synced. Existing
// results are never overwritten, even if another process creates one mid-copy.
func Concatenate(ctx context.Context, paths []string, target string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(paths) == 0 {
		return 0, errors.New("нет исходных файлов")
	}
	for _, src := range paths {
		if SameFilePath(src, target) {
			return 0, errors.New("целевой файл совпадает с исходным")
		}
		info, err := os.Lstat(src)
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() {
			return 0, errors.New("исходник не является обычным файлом")
		}
	}
	if _, err := os.Lstat(target); err == nil {
		return 0, errors.New("целевой файл уже существует")
	} else if !os.IsNotExist(err) {
		return 0, err
	}

	stage := target + ".joining.part"
	f, err := os.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
	if err != nil {
		return 0, err
	}
	defer os.Remove(stage)
	defer f.Close()

	buf := make([]byte, 1<<20)
	var size int64
	dst := &cancelableWriter{ctx: ctx, writer: f, dir: filepath.Dir(target), check: ffmpeg.ResourceLimits(ctx).CheckSpace}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		input, openErr := os.Open(path)
		if openErr != nil {
			return 0, openErr
		}
		n, copyErr := io.CopyBuffer(dst, input, buf)
		closeErr := input.Close()
		size += n
		if copyErr != nil {
			return 0, copyErr
		}
		if closeErr != nil {
			return 0, closeErr
		}
	}
	if size == 0 {
		return 0, errors.New("исходные части пусты")
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// A rename would replace a file created by another worker between the
	// initial existence check and commit. A hard link is an atomic, no-clobber
	// publish operation on the same filesystem (stage and target share a dir).
	if err := os.Link(stage, target); err != nil {
		return 0, err
	}
	return size, nil
}

type cancelableWriter struct {
	ctx        context.Context
	writer     io.Writer
	dir        string
	check      func(string) error
	untilCheck int
}

func (w *cancelableWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.check != nil && w.untilCheck <= 0 {
		if err := w.check(w.dir); err != nil {
			return 0, err
		}
		w.untilCheck = 8 << 20
	}
	w.untilCheck -= len(p)
	return w.writer.Write(p)
}
