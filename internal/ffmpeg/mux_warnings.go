package ffmpeg

import (
	"errors"
	"fmt"
	"strings"
)

var ErrCorruptPacket = errors.New("повреждён пакет исходного потока")

func CopyWarningError(reason string) error {
	kind := ErrTimelineExceeded
	switch reason {
	case "packet corrupt", "corrupt input packet", "pes packet size mismatch",
		"invalid nal unit size", "error splitting the input into nal units":
		kind = ErrCorruptPacket
	}
	return fmt.Errorf("%w: FFmpeg сообщил %s", kind, reason)
}

// Do not silently accept a successful FFmpeg exit with broken DTS/PES.
// Some muxers auto-correct these warnings; the resulting file is not
// guaranteed compatible with QuickTime's hardware decoder.
func FatalCopyMuxWarning(stderr string) string {
	lowered := strings.ToLower(stderr)
	for _, marker := range []string{
		"non-monotonous dts", "non-monotonic dts", "non monotonically increasing dts",
		"invalid dts", "dts out of order", "packet corrupt",
		"corrupt input packet", "pes packet size mismatch",
		"invalid nal unit size", "error splitting the input into nal units",
		// The MP4 muxer can return exit 0 after producing dozens of hours
		// of fake duration from a short HLS recording.
		"pts has no value", "invalid packet duration",
		"timestamps are unset", "unset timestamps",
	} {
		if strings.Contains(lowered, marker) {
			return marker
		}
	}
	// Avoid rejecting unrelated benign warnings about range limits.
	if strings.Contains(lowered, "packet duration:") && strings.Contains(lowered, "is out of range") {
		return "packet duration is out of range"
	}
	return ""
}
