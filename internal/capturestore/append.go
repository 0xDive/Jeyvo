package capturestore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/tsstream"
)

// SegmentCommit describes one decoded, already validated HLS fragment.
// Recording policy (missing sequences, discontinuities and stream selection)
// stays with the caller; only the durable media and checkpoint commit lives here.
type SegmentCommit struct {
	Duration         float64
	Segments         int
	Sequence         uint64
	Missing          uint64
	Rewrite          *tsstream.RewriteState
	PackedAudioClock *uint64
}

// WriteAll writes one complete fragment (including an fMP4 init prefix) or
// returns an error. The caller must not expose bytes until it has committed a
// checkpoint for the corresponding media fragment.
func WriteAll(file *os.File, data []byte) error {
	n, err := file.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// captureFileMatches ensures an external rename/symlink replacement cannot
// redirect a committed checkpoint to a different inode than the live writer.
func captureFileMatches(file *os.File, path string) error {
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	named, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !named.Mode().IsRegular() || !os.SameFile(opened, named) {
		return errors.New("capture source changed during commit")
	}
	return nil
}

// AppendSegment is the capture-side transaction: append, fsync, write the
// authenticated checkpoint, then expose the new metadata. If any step fails,
// roll back the uncommitted bytes. unsafe is true if rollback could not be
// durably confirmed; callers must retain that file as .part, not seal it.
func AppendSegment(file *os.File, path string, previous Part, data []byte, commit SegmentCommit) (next Part, offset int64, unsafe bool, err error) {
	if len(data) == 0 || commit.Segments < 1 || (previous.Path != "" && filepath.Clean(previous.Path) != filepath.Clean(path)) {
		return previous, 0, false, errors.New("invalid capture commit")
	}
	if err = captureFileMatches(file, path); err != nil {
		return previous, 0, false, err
	}
	offset, err = file.Seek(0, io.SeekCurrent)
	if err != nil {
		return previous, 0, false, err
	}
	if err = WriteAll(file, data); err == nil {
		err = file.Sync()
	}
	next = previous
	next.Bytes = offset + int64(len(data))
	next.Duration += commit.Duration
	if err == nil {
		err = captureFileMatches(file, path)
	}
	if err == nil {
		err = Save(path, next, commit.Segments, commit.Sequence, commit.Missing, commit.Rewrite, commit.PackedAudioClock, data)
	}
	if err != nil {
		// A successful truncation alone is insufficient: the prior durable
		// prefix must survive a crash before the caller tries another segment.
		rollbackErr := file.Truncate(offset)
		if rollbackErr == nil {
			_, rollbackErr = file.Seek(offset, io.SeekStart)
		}
		if rollbackErr == nil {
			rollbackErr = file.Sync()
		}
		if rollbackErr != nil {
			return previous, offset, true, fmt.Errorf("сегмент не сохранён: %v (откат не удался: %w)", err, rollbackErr)
		}
		return previous, offset, false, err
	}
	return next, offset, false, nil
}
