package segments

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// fMP4's tfdt is the decode time of the first sample in one track's own
// timescale. The trun/tfhd sample durations determine its exact end. We can
// ignore a redundant HLS DISCONTINUITY only when EVERY track begins exactly
// where its previously committed fragment ended. Guesses are prohibited.
type FMP4ClockRange struct{ Start, End uint64 }

func scanFMP4Boxes(data []byte, fn func(typ string, payload []byte) error) error {
	for pos := 0; pos < len(data); {
		if len(data)-pos < 8 {
			return errors.New("incomplete ISO BMFF box header")
		}
		n := uint64(binary.BigEndian.Uint32(data[pos : pos+4]))
		h := uint64(8)
		typ := string(data[pos+4 : pos+8])
		if n == 1 {
			if len(data)-pos < 16 {
				return errors.New("incomplete extended ISO BMFF box")
			}
			n, h = binary.BigEndian.Uint64(data[pos+8:pos+16]), 16
		}
		if n < h || n > uint64(len(data)-pos) {
			return errors.New("invalid ISO BMFF box size")
		}
		if err := fn(typ, data[pos+int(h):pos+int(n)]); err != nil {
			return err
		}
		pos += int(n)
	}
	return nil
}

func parseFMP4TrackFragment(data []byte) (uint32, FMP4ClockRange, error) {
	var id uint32
	var base uint64
	var defaultDuration uint32
	var foundTFHD, foundTFDT, foundTRUN bool
	var duration uint64
	err := scanFMP4Boxes(data, func(typ string, box []byte) error {
		switch typ {
		case "tfhd":
			if foundTFHD || len(box) < 8 || box[0] != 0 {
				return errors.New("invalid/duplicate fMP4 tfhd")
			}
			foundTFHD = true
			flags := uint32(box[1])<<16 | uint32(box[2])<<8 | uint32(box[3])
			id = binary.BigEndian.Uint32(box[4:8])
			if id == 0 {
				return errors.New("zero fMP4 track ID")
			}
			at := 8
			for _, optional := range []struct {
				flag uint32
				size int
			}{{1, 8}, {2, 4}} {
				if flags&optional.flag != 0 {
					at += optional.size
				}
			}
			if flags&0x8 != 0 {
				if at+4 > len(box) {
					return errors.New("short tfhd duration")
				}
				defaultDuration = binary.BigEndian.Uint32(box[at : at+4])
				at += 4
			}
			if flags&0x10 != 0 {
				at += 4
			}
			if flags&0x20 != 0 {
				at += 4
			}
			if at > len(box) {
				return errors.New("truncated tfhd defaults")
			}
		case "tfdt":
			if foundTFDT || len(box) < 8 {
				return errors.New("invalid/duplicate fMP4 tfdt")
			}
			foundTFDT = true
			if box[0] == 0 {
				base = uint64(binary.BigEndian.Uint32(box[4:8]))
			} else if box[0] == 1 && len(box) >= 12 {
				base = binary.BigEndian.Uint64(box[4:12])
			} else {
				return errors.New("invalid tfdt version/length")
			}
		case "trun":
			if len(box) < 8 || box[0] > 1 {
				return errors.New("invalid fMP4 trun")
			}
			foundTRUN = true
			flags := uint32(box[1])<<16 | uint32(box[2])<<8 | uint32(box[3])
			count := binary.BigEndian.Uint32(box[4:8])
			if count == 0 || count > 1000000 {
				return errors.New("invalid trun sample count")
			}
			pos := 8
			if flags&1 != 0 {
				pos += 4
			}
			if flags&4 != 0 {
				pos += 4
			}
			fields := 0
			for _, flag := range []uint32{0x100, 0x200, 0x400, 0x800} {
				if flags&flag != 0 {
					fields += 4
				}
			}
			if pos > len(box) || uint64(count)*uint64(fields) > uint64(len(box)-pos) {
				return errors.New("truncated trun sample data")
			}
			for i := uint32(0); i < count; i++ {
				sampleDuration := defaultDuration
				if flags&0x100 != 0 {
					sampleDuration = binary.BigEndian.Uint32(box[pos : pos+4])
					pos += 4
				}
				if sampleDuration == 0 {
					return errors.New("no proven trun/tfhd sample duration")
				}
				if flags&0x200 != 0 {
					pos += 4
				}
				if flags&0x400 != 0 {
					pos += 4
				}
				if flags&0x800 != 0 {
					pos += 4
				}
				if duration > ^uint64(0)-uint64(sampleDuration) {
					return errors.New("fMP4 clock overflow")
				}
				duration += uint64(sampleDuration)
			}
		}
		return nil
	})
	if err != nil {
		return 0, FMP4ClockRange{}, err
	}
	if !foundTFHD || !foundTFDT || !foundTRUN || duration == 0 || base > ^uint64(0)-duration {
		return 0, FMP4ClockRange{}, errors.New("incomplete fMP4 track timing")
	}
	return id, FMP4ClockRange{Start: base, End: base + duration}, nil
}

func InspectFMP4Clocks(data []byte) (map[uint32]FMP4ClockRange, error) {
	if err := ValidateFMP4Fragment(data); err != nil {
		return nil, err
	}
	result := make(map[uint32]FMP4ClockRange)
	moofs := 0
	err := scanFMP4Boxes(data, func(typ string, box []byte) error {
		if typ != "moof" {
			return nil
		}
		moofs++
		return scanFMP4Boxes(box, func(t string, payload []byte) error {
			if t != "traf" {
				return nil
			}
			track, span, err := parseFMP4TrackFragment(payload)
			if err != nil {
				return err
			}
			if prev, ok := result[track]; ok {
				if prev.End != span.Start {
					return errors.New("non-contiguous trafs within fragment")
				}
				span.Start = prev.Start
			}
			result[track] = span
			return nil
		})
	})
	if err != nil || moofs == 0 || len(result) == 0 {
		return nil, fmt.Errorf("cannot authenticate fMP4 clock: %v", err)
	}
	return result, nil
}

func SameFMP4ClockSeam(before, incoming []byte) bool {
	b, err := InspectFMP4Clocks(before)
	if err != nil {
		return false
	}
	a, err := InspectFMP4Clocks(incoming)
	if err != nil || len(a) != len(b) {
		return false
	}
	for track, span := range b {
		next, exists := a[track]
		if !exists || next.Start != span.End {
			return false
		}
	}
	return true
}
