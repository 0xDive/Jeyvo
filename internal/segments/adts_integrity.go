package segments

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
)

// CheckADTSPrefix validates every complete ADTS frame in the captured prefix.
// Audio is read in small pieces, not loaded into RAM with a 12-hour capture.
// Packed AAC with ID3 private timestamps is still deliberately unsupported by
// this stricter fallback, because silently dropping ID3 would harm sync.
func CheckADTSPrefix(f *os.File, size int64) error {
	return checkADTSFrames(f, size)
}

func ValidateADTSFragment(data []byte) error {
	if err := checkADTSFrames(bytes.NewReader(data), int64(len(data))); err != nil {
		return fmt.Errorf("%w: %v", ErrCorruptSegment, err)
	}
	return nil
}

// Buffered sequential scan: a long AAC recording may have millions of tiny
// frames. Doing one os.File.ReadAt syscall per frame made crash recovery
// prohibitively slow; this keeps memory constant and validates every header.
func checkADTSFrames(f io.ReaderAt, size int64) error {
	if size < 7 {
		return errors.New("AAC source is shorter than an ADTS frame")
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, size), 64<<10)
	for pos := int64(0); pos < size; {
		if size-pos < 7 {
			return errors.New("ADTS has a truncated header")
		}
		hdr, err := r.Peek(7)
		if err != nil {
			return err
		}
		if hdr[0] != 0xff || hdr[1]&0xf6 != 0xf0 || (hdr[2]>>6) == 3 {
			return errors.New("invalid ADTS sync or profile")
		}
		headerLen := int64(7)
		if hdr[1]&1 == 0 {
			headerLen = 9
		}
		length := int64(hdr[3]&3)<<11 | int64(hdr[4])<<3 | int64(hdr[5]>>5)
		if length < headerLen || pos+length > size {
			return errors.New("truncated ADTS frame")
		}
		if headerLen == 9 {
			if _, err := r.Peek(9); err != nil {
				return err
			}
		}
		if _, err := io.CopyN(io.Discard, r, length); err != nil {
			return err
		}
		pos += length
	}
	return nil
}
