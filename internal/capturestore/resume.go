package capturestore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/segments"
)

func Resume(stem string, index int, trustedBytes ...int64) (*os.File, Part, Checkpoint, error) {
	pending, err := FindPending(stem, index)
	if err != nil {
		return nil, Part{}, Checkpoint{}, err
	}
	if pending == "" {
		return nil, Part{}, Checkpoint{}, os.ErrNotExist
	}
	if IsTransportStream(pending) {
		return resumeTS(stem, index, trustedBytes...)
	}
	st, err := os.Lstat(pending)
	if err != nil {
		return nil, Part{}, Checkpoint{}, err
	}
	cp, err := Load(pending)
	if err != nil {
		return nil, Part{}, Checkpoint{}, err
	}
	if cp.Version != 2 || cp.Bytes <= 0 || cp.Bytes > st.Size() || cp.LastSegmentBytes <= 0 {
		return nil, Part{}, Checkpoint{}, errors.New("missing strong checkpoint for non-TS capture")
	}
	if filepath.Ext(filepath.Base(pending[:len(pending)-len(".part")])) == ".mp4" && cp.InitBytes == 0 {
		return nil, Part{}, Checkpoint{}, errors.New("fMP4 resume without authenticated init")
	}
	f, err := os.OpenFile(pending, os.O_RDWR, 0)
	if err != nil {
		return nil, Part{}, Checkpoint{}, err
	}
	fail := func(e error) (*os.File, Part, Checkpoint, error) {
		_ = f.Close()
		return nil, Part{}, Checkpoint{}, e
	}
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(st, actual) {
		return fail(errors.New("source changed while opening"))
	}
	if err = checkCapturePrefixOpen(f, SourceExtension(pending), cp.Bytes); err != nil {
		return fail(fmt.Errorf("invalid committed media prefix: %w", err))
	}
	if err = ValidateTail(f, cp); err != nil {
		return fail(err)
	}
	if actual.Size() > cp.Bytes {
		if err = f.Truncate(cp.Bytes); err != nil {
			return fail(err)
		}
		if err = f.Sync(); err != nil {
			return fail(err)
		}
	}
	if _, err = f.Seek(cp.Bytes, io.SeekStart); err != nil {
		return fail(err)
	}
	return f, Part{Path: pending, Bytes: cp.Bytes, Duration: cp.Duration}, cp, nil
}

// Validate through the very descriptor subsequently truncated; never reopen
// the path after checking its inode, as it could be swapped between calls.
func checkCapturePrefixOpen(f *os.File, ext string, size int64) error {
	switch ext {
	case ".ts":
		return CheckTSPacketsSized(f, size)
	case ".mp4":
		return CheckMP4BoxesSized(f, size)
	case ".aac":
		return segments.CheckADTSPrefix(f, size)
	default:
		return errors.New("unsupported resumed media format")
	}
}
