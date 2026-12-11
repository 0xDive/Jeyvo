package app

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/0xDive/jeyvo/internal/tsstream"
)

const maxSeamInspectionBytes int64 = 16 << 20

func seamlessTSTransition(prev, next []byte) bool { return tsstream.SeamlessTransition(prev, next) }

var errTSSeamTooLarge = errors.New("TS seam exceeds bounded inspection window")

// readCommittedTSSeam reads exactly the last authenticated fragment, not an
// uncommitted crash suffix. The capture writer remains write-only.
func readCommittedTSSeam(f *os.File, partPath string, offset int64) ([]byte, error) {
	cp, err := loadSegmentCheckpoint(partPath)
	if err != nil {
		return nil, fmt.Errorf("HLS seam checkpoint: %w", err)
	}
	if cp.LastSegmentBytes > maxSeamInspectionBytes {
		return nil, errTSSeamTooLarge
	}
	if cp.Version != 2 || cp.Bytes != offset || cp.LastSegmentBytes <= 0 {
		return nil, errors.New("HLS seam segment cannot be authenticated")
	}
	r, err := os.Open(partPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	a, errA := f.Stat()
	b, errB := r.Stat()
	if errA != nil || errB != nil || !a.Mode().IsRegular() || !b.Mode().IsRegular() || !os.SameFile(a, b) {
		return nil, errors.New("HLS source changed during seam inspection")
	}
	data := make([]byte, cp.LastSegmentBytes)
	if _, err := io.ReadFull(io.NewSectionReader(r, cp.Bytes-cp.LastSegmentBytes, cp.LastSegmentBytes), data); err != nil {
		return nil, err
	}
	if err := validateCheckpointTail(r, cp); err != nil {
		return nil, err
	}
	return data, nil
}
