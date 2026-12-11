package app

import (
	"os"

	"github.com/0xDive/jeyvo/internal/segments"
)

// Capture calls the independent segment parsers. The shared sentinel ensures
// a damaged segment keeps the same retry classification across packages.
const packedAACClockOwner = segments.PackedAACClockOwner

var errCorruptSegment = segments.ErrCorruptSegment

func validateTransportSegment(data []byte) error { return segments.ValidateTransportSegment(data) }
func validateFMP4Fragment(data []byte) error     { return segments.ValidateFMP4Fragment(data) }

func checkADTSPrefix(file *os.File, size int64) error     { return segments.CheckADTSPrefix(file, size) }
func stripPackedAAC(data []byte) ([]byte, *uint64, error) { return segments.StripPackedAAC(data) }
func isADTS(data []byte) bool                             { return segments.IsADTS(data) }
