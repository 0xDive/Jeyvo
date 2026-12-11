package capturestore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ResumeTS reopens only a previously committed, generated transport
// stream in its original work folder. A checkpoint is not permission to append
// to an arbitrary file: the full committed prefix must still validate.
// No mutations occur unless the file and checkpoint passed validation.
func resumeTS(stem string, partIndex int, trustedBytes ...int64) (*os.File, Part, Checkpoint, error) {
	var empty Checkpoint
	if partIndex < 1 {
		return nil, Part{}, empty, errors.New("invalid part index")
	}
	path := filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d.ts.part", partIndex))
	st, err := os.Lstat(path)
	if err != nil {
		return nil, Part{}, empty, err
	}
	if !st.Mode().IsRegular() {
		return nil, Part{}, empty, errors.New("unsafe capture path")
	}
	cp, err := Load(path)
	if err != nil {
		return nil, Part{}, empty, fmt.Errorf("no trusted capture checkpoint: %w", err)
	}
	if cp.Bytes > st.Size() || cp.Bytes < 188 || cp.Bytes%188 != 0 {
		return nil, Part{}, empty, errors.New("capture checkpoint outside TS bounds")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, Part{}, empty, err
	}
	closeOnError := func(err error) (*os.File, Part, Checkpoint, error) {
		_ = f.Close()
		return nil, Part{}, empty, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		return closeOnError(errors.New("capture path changed during open"))
	}
	// This fast path is only supplied by the SAME live worker which just
	// fsynced the prefix. All other calls, including application restarts,
	// validate every MPEG-TS sync packet on disk.
	trusted := len(trustedBytes) > 0 && trustedBytes[0] == cp.Bytes && cp.Version == 2
	if !trusted {
		if err := CheckTSPacketsSized(f, cp.Bytes); err != nil {
			return closeOnError(fmt.Errorf("capture checkpoint prefix is damaged: %w", err))
		}
	}
	if err := ValidateTail(f, cp); err != nil {
		return closeOnError(err)
	}
	// The crash could have left an uncommitted fragment at EOF. It is safe
	// to discard only that suffix, never any of the committed bytes.
	if opened.Size() > cp.Bytes {
		if err := f.Truncate(cp.Bytes); err != nil {
			return closeOnError(err)
		}
		if err := f.Sync(); err != nil {
			return closeOnError(err)
		}
	}
	if _, err := f.Seek(cp.Bytes, io.SeekStart); err != nil {
		return closeOnError(err)
	}
	return f, Part{Path: path, Bytes: cp.Bytes, Duration: cp.Duration}, cp, nil
}
