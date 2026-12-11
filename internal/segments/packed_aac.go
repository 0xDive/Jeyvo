package segments

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// HLS packed audio may prepend ID3v2 PRIV timestamps to each AAC segment.
// Those timestamps describe a 90-kHz clock, not AAC frames. Keeping ID3
// inside a concatenated ADTS file can break subsequent decoders, so we verify
// the metadata and store only the original (unmodified) ADTS frame bytes.
// The tag is never silently discarded unless its framing and clock are valid.
const (
	packedAACMaxID3            = 1 << 20
	PackedAACClockOwner        = "com.apple.streaming.transportStreamTimestamp"
	packedAACClockMask  uint64 = (1 << 33) - 1
)

func syncSafeID3(b []byte) (uint32, bool) {
	if len(b) != 4 {
		return 0, false
	}
	for _, c := range b {
		if c&0x80 != 0 {
			return 0, false
		}
	}
	return uint32(b[0])<<21 | uint32(b[1])<<14 | uint32(b[2])<<7 | uint32(b[3]), true
}

func id3ClockFrame(data []byte, version byte) (uint64, bool, error) {
	if len(data) < 10 {
		return 0, false, errors.New("short ID3 PRIV frame")
	}
	payload := data[10:]
	ownerEnd := bytes.IndexByte(payload, 0)
	if ownerEnd < 0 {
		return 0, false, errors.New("ID3 PRIV owner has no terminator")
	}
	if string(payload[:ownerEnd]) != PackedAACClockOwner {
		return 0, false, nil
	}
	if len(payload[ownerEnd+1:]) != 8 {
		return 0, false, errors.New("invalid HLS PRIV timestamp size")
	}
	timebase := binary.BigEndian.Uint64(payload[ownerEnd+1:])
	if timebase & ^packedAACClockMask != 0 {
		return 0, false, errors.New("invalid HLS 33-bit PRIV timestamp")
	}
	_ = version
	return timebase, true, nil
}

// StripPackedAAC returns an ADTS-only segment and the optional 33-bit ID3
// timestamp. All ID3 tag/frame lengths are bounded before allocating or
// reading. Malformed/truncated tags are treated as retryable media corruption.
func StripPackedAAC(input []byte) ([]byte, *uint64, error) {
	if len(input) == 0 {
		return nil, nil, fmt.Errorf("%w: empty packed AAC", ErrCorruptSegment)
	}
	data := input
	var timestamp *uint64
	tagCount := 0
	for len(data) >= 3 && string(data[:3]) == "ID3" {
		tagCount++
		if tagCount > 4 || len(data) < 10 {
			return nil, nil, fmt.Errorf("%w: invalid number/size of ID3 tags", ErrCorruptSegment)
		}
		major, revision, flags := data[3], data[4], data[5]
		if (major != 3 && major != 4) || revision == 0xff || flags&0x80 != 0 || flags&0x40 != 0 {
			// Unsynchronization and extended headers need extra rewriting;
			// do not guess where AAC starts or produce an invalid output.
			return nil, nil, fmt.Errorf("%w: unsupported ID3 format or flags", ErrCorruptSegment)
		}
		if (major == 3 && flags&^byte(0x20) != 0) || (major == 4 && flags&^byte(0x30) != 0) {
			return nil, nil, fmt.Errorf("%w: unsupported ID3 flags", ErrCorruptSegment)
		}
		size, ok := syncSafeID3(data[6:10])
		if !ok || size > packedAACMaxID3 || int(size)+10 > len(data) {
			return nil, nil, fmt.Errorf("%w: invalid ID3 tag size", ErrCorruptSegment)
		}
		frameData := data[10 : 10+size]
		for len(frameData) >= 10 {
			if bytes.Equal(frameData[:4], []byte{0, 0, 0, 0}) {
				break
			}
			id := frameData[:4]
			for _, char := range id {
				if !(char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
					return nil, nil, fmt.Errorf("%w: invalid ID3 frame identifier", ErrCorruptSegment)
				}
			}
			var frameSize uint32
			if major == 4 {
				frameSize, ok = syncSafeID3(frameData[4:8])
			} else {
				frameSize = binary.BigEndian.Uint32(frameData[4:8])
				ok = true
			}
			if !ok || uint64(frameSize)+10 > uint64(len(frameData)) || frameSize == 0 {
				return nil, nil, fmt.Errorf("%w: invalid ID3 frame size", ErrCorruptSegment)
			}
			frame := frameData[:10+frameSize]
			if string(id) == "PRIV" {
				if frame[8] != 0 || frame[9] != 0 {
					return nil, nil, fmt.Errorf("%w: unsupported ID3 PRIV frame flags", ErrCorruptSegment)
				}
				value, matched, err := id3ClockFrame(frame, major)
				if err != nil {
					return nil, nil, fmt.Errorf("%w: %v", ErrCorruptSegment, err)
				}
				if matched {
					if timestamp != nil && *timestamp != value {
						return nil, nil, fmt.Errorf("%w: conflicting ID3 timestamps", ErrCorruptSegment)
					}
					timestamp = &value
				}
			}
			frameData = frameData[len(frame):]
		}
		consumed := int(size) + 10
		if major == 4 && flags&0x10 != 0 {
			if len(data) < consumed+10 || string(data[consumed:consumed+3]) != "3DI" {
				return nil, nil, fmt.Errorf("%w: missing ID3 footer", ErrCorruptSegment)
			}
			consumed += 10
		}
		data = data[consumed:]
	}
	if tagCount > 0 && timestamp == nil {
		return nil, nil, fmt.Errorf("%w: HLS packed AAC is missing PRIV timestamp", ErrCorruptSegment)
	}
	if err := ValidateADTSFragment(data); err != nil {
		return nil, nil, err
	}
	return data, timestamp, nil
}
