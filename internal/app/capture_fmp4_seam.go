package app

import (
	"errors"
	"os"

	"github.com/0xDive/jeyvo/internal/segments"
)

func inspectFMP4Clocks(data []byte) (map[uint32]segments.FMP4ClockRange, error) {
	return segments.InspectFMP4Clocks(data)
}
func sameFMP4ClockSeam(before, after []byte) bool {
	return segments.SameFMP4ClockSeam(before, after)
}

// The writer descriptor is opened write-only. Obtain a second descriptor of
// the SAME inode, limit reads to the checkpoint-authenticated final segment,
// and reject a swapped file or an unbounded allocation. No mutation on error.
func readCommittedFMP4Seam(writer *os.File, pendingPath string, offset int64) ([]byte, error) {
	current, err := writer.Stat()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(pendingPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(current, opened) {
		return nil, errors.New("fMP4 capture file changed")
	}
	cp, err := loadSegmentCheckpoint(pendingPath)
	if err != nil || cp.Version != 2 || cp.Bytes != offset || cp.InitBytes <= 0 || cp.LastSegmentBytes <= 0 || cp.LastSegmentBytes > maxSeamInspectionBytes {
		return nil, errors.New("fMP4 seam checkpoint not verifiable")
	}
	if err := validateCheckpointTail(f, cp); err != nil {
		return nil, err
	}
	buf := make([]byte, cp.LastSegmentBytes)
	if _, err := f.ReadAt(buf, cp.Bytes-cp.LastSegmentBytes); err != nil {
		return nil, err
	}
	return buf, nil
}
