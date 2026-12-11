package capturestore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type progressReader struct {
	ctx        context.Context
	src        io.Reader
	onProgress func(int64)
	count      int64
}

func (r *progressReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > 1024*1024 {
		p = p[:1024*1024]
	}
	n, err := r.src.Read(p)
	r.count += int64(n)
	if n > 0 && r.onProgress != nil {
		r.onProgress(r.count)
	}
	return n, err
}

// Returns an existing copy only if it matches the *entire* committed prefix.
// This makes restart between atomic file publication and record update safe.
func verifyPreparedPrefix(ctx context.Context, src string, dest string, committed int64) error {
	sourceInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !sourceInfo.Mode().IsRegular() || sourceInfo.Size() < committed {
		return errors.New("source is not a complete regular file")
	}
	srcF, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcF.Close()
	openedSource, err := srcF.Stat()
	if err != nil || !os.SameFile(sourceInfo, openedSource) {
		return errors.New("source replaced during verification")
	}
	if err := validatePreparedFile(dest); err != nil {
		return err
	}
	dstF, err := os.Open(dest)
	if err != nil {
		return err
	}
	defer dstF.Close()
	named, err := os.Lstat(dest)
	if err != nil || !named.Mode().IsRegular() {
		return errors.New("prepared source is not a regular file")
	}
	ds, err := dstF.Stat()
	if err != nil {
		return err
	}
	if !ds.Mode().IsRegular() || !os.SameFile(named, ds) || ds.Size() != committed {
		return errors.New("previous staged source has different length")
	}
	a := sha256.New()
	b := sha256.New()
	if _, err = io.CopyN(a, &progressReader{ctx: ctx, src: srcF}, committed); err != nil {
		return err
	}
	if _, err = io.Copy(b, &progressReader{ctx: ctx, src: dstF}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var x, y [sha256.Size]byte
	copy(x[:], a.Sum(nil))
	copy(y[:], b.Sum(nil))
	if x != y {
		return errors.New("existing staged source differs from the checkpointed original")
	}
	return CheckMediaPrefix(dest, committed)
}

// PrepareVerifiedTS creates a separate, verified copy of the committed TS
// prefix without modifying the original .part or its checkpoint. The caller
// validates the source and destination against its configured recording root.
func PrepareVerifiedTS(ctx context.Context, src, dest string, cp Checkpoint, progress func(int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasSuffix(strings.ToLower(src), ".ts.part") || !strings.EqualFold(filepath.Ext(dest), ".ts") || filepath.Clean(src) == filepath.Clean(dest) {
		return errors.New("invalid TS recovery source or destination")
	}
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || cp.Version != 2 || cp.Bytes > st.Size() || cp.Bytes < 188 || cp.Bytes%188 != 0 {
		return errors.New("unverified TS committed boundary")
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	fst, e := f.Stat()
	if e != nil || !os.SameFile(st, fst) {
		f.Close()
		return errors.New("source replaced while preparing")
	}
	if e = ValidateTail(f, cp); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if err = CheckMediaPrefix(src, cp.Bytes); err != nil {
		return fmt.Errorf("TS structure invalid: %w", err)
	}
	if _, err = os.Lstat(dest); err == nil {
		if err = validatePreparedFile(dest); err != nil {
			return err
		}
		if err = verifyPreparedPrefix(ctx, src, dest, cp.Bytes); err == nil && progress != nil {
			progress(cp.Bytes)
		}
		return err
	} else if !os.IsNotExist(err) {
		return err
	}
	// The temporary file is created next to its final name. Hard-linking it
	// into place is atomic and refuses to replace an existing file on all
	// supported local filesystems. No source inode is ever linked or altered.
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".preparing-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	srcF, err := os.Open(src)
	if err != nil {
		tmp.Close()
		return err
	}
	opened, statErr := srcF.Stat()
	if statErr != nil || !os.SameFile(st, opened) {
		_ = srcF.Close()
		_ = tmp.Close()
		return errors.New("source replaced before preparing")
	}
	readProgress := &progressReader{ctx: ctx, src: srcF, onProgress: progress}
	copied, err := io.CopyN(tmp, readProgress, cp.Bytes)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if closeErr := srcF.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if copied != cp.Bytes {
		return io.ErrUnexpectedEOF
	}
	// The temporary name has .tmp, so call the TS framing validator directly.
	checkFile, e := os.Open(tmpPath)
	if e != nil {
		return e
	}
	checkErr := CheckTSPacketsSized(checkFile, cp.Bytes)
	_ = checkFile.Close()
	if checkErr != nil {
		return checkErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Re-verify the tail after copying, catching any accidental concurrent
	// modification of the input while it was being read.
	checkF, err := os.Open(src)
	if err != nil {
		return err
	}
	current, statErr := os.Lstat(src)
	opened, openErr := checkF.Stat()
	if statErr != nil || openErr != nil || !os.SameFile(st, current) || !os.SameFile(st, opened) {
		err = errors.New("source replaced during preparation")
	} else {
		err = ValidateTail(checkF, cp)
	}
	_ = checkF.Close()
	if err != nil {
		return err
	}
	if err = os.Link(tmpPath, dest); err != nil {
		// Another attempt may have published the same name; never overwrite.
		if _, stErr := os.Lstat(dest); stErr == nil {
			return verifyPreparedPrefix(ctx, src, dest, cp.Bytes)
		}
		return fmt.Errorf("could not publish prepared file without overwrite: %w", err)
	}
	if directory, e := os.Open(dir); e == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

// validatePreparedFile refuses symlinks and non-file destinations on retry.
func validatePreparedFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("prepared source is not a regular file")
	}
	return nil
}
