package segments

import (
	"encoding/binary"
	"fmt"
)

// A CDN can return HTTP 200 and still send an incomplete CMAF fragment.
// Reject it inside the same retry loop used by MPEG-TS, before fsync and
// before the HLS cursor/checkpoint is advanced. Top-level MP4 box framing
// is verified without decoding video or relying on external processes.
func ValidateFMP4Fragment(data []byte) error {
	if len(data) < 16 {
		return fmt.Errorf("%w: fMP4 segment is too short", ErrCorruptSegment)
	}
	var pendingMoof, moofs, mdats int
	for offset := 0; offset < len(data); {
		if len(data)-offset < 8 {
			return fmt.Errorf("%w: truncated MP4 box header", ErrCorruptSegment)
		}
		size := uint64(binary.BigEndian.Uint32(data[offset:]))
		box := string(data[offset+4 : offset+8])
		header := uint64(8)
		if size == 1 {
			if len(data)-offset < 16 {
				return fmt.Errorf("%w: short extended MP4 header", ErrCorruptSegment)
			}
			size = binary.BigEndian.Uint64(data[offset+8:])
			header = 16
		}
		if size == 0 {
			size = uint64(len(data) - offset)
		}
		if size < header || size > uint64(len(data)-offset) {
			return fmt.Errorf("%w: truncated fMP4 %s box", ErrCorruptSegment, box)
		}
		switch box {
		case "styp", "sidx", "prft", "emsg", "free", "skip": // allowed independent fragment metadata
		case "moof":
			if pendingMoof != 0 {
				return fmt.Errorf("%w: moof without preceding media", ErrCorruptSegment)
			}
			pendingMoof = 1
			moofs++
		case "mdat":
			if pendingMoof != 1 {
				return fmt.Errorf("%w: media precedes its moof", ErrCorruptSegment)
			}
			pendingMoof = 0
			mdats++
		default:
			// ISO BMFF permits vendor/format-specific metadata boxes. Treat
			// them as opaque only when the box name and framing are sane;
			// requiring an arbitrary allowlist would reject valid origins.
			for i := 0; i < 4; i++ {
				if box[i] < 0x20 || box[i] > 0x7e {
					return fmt.Errorf("%w: invalid fMP4 box name", ErrCorruptSegment)
				}
			}
		}
		offset += int(size)
	}
	if pendingMoof != 0 || moofs == 0 || mdats == 0 {
		return fmt.Errorf("%w: no complete moof/mdat pair", ErrCorruptSegment)
	}
	return nil
}
