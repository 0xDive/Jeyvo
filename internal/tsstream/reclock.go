package tsstream

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/0xDive/jeyvo/internal/segments"
)

// RewriteState describes one HLS timestamp/continuity epoch. It is stored
// with each durable segment checkpoint: on restart, the following segment must
// receive the SAME transform, not an independently guessed offset.
// A single 90kHz offset is applied to PCR, PTS and DTS in every elementary
// stream. Independent per-track timestamp guesses would destroy A/V sync.
type RewriteState struct {
	ClockShift uint64           `json:"clock_shift_90khz"`
	CCShift    map[uint16]uint8 `json:"cc_shift"`
}

func CloneRewrite(s *RewriteState) *RewriteState {
	if s == nil {
		return nil
	}
	out := &RewriteState{ClockShift: s.ClockShift, CCShift: make(map[uint16]uint8, len(s.CCShift))}
	for pid, shift := range s.CCShift {
		out.CCShift[pid] = shift
	}
	return out
}

func ValidRewrite(s *RewriteState) bool {
	if s == nil {
		return true
	}
	if s.ClockShift >= ClockModulo || len(s.CCShift) < 3 || len(s.CCShift) > 64 {
		return false
	}
	for pid, shift := range s.CCShift {
		if pid >= 0x1fff || shift > 15 {
			return false
		}
	}
	return true
}

func writeTSClock(dst []byte, clock uint64) error {
	if len(dst) < 5 || dst[0]&1 == 0 || dst[2]&1 == 0 || dst[4]&1 == 0 {
		return errors.New("invalid MPEG PES timestamp markers")
	}
	clock %= ClockModulo
	dst[0] = dst[0]&0xf0 | byte((clock>>30)&7)<<1 | 1
	dst[1] = byte(clock >> 22)
	dst[2] = byte((clock>>15)&0x7f)<<1 | 1
	dst[3] = byte(clock >> 7)
	dst[4] = byte(clock&0x7f)<<1 | 1
	return nil
}

// ApplyRewrite changes only transport CC, PCR base, and PES PTS/DTS.
// Payload, PSI sections, codec parameters and PCR extension remain untouched.
// It fails closed on incomplete PES headers, encrypted TS or malformed packets.
// Never apply this to a non-TS segment (fMP4, ADTS, etc).
func ApplyRewrite(data []byte, state *RewriteState) ([]byte, error) {
	if state == nil {
		return data, nil
	}
	if !ValidRewrite(state) {
		return nil, errors.New("invalid TS rewrite state")
	}
	if err := segments.ValidateTransportSegment(data); err != nil {
		return nil, err
	}
	out := bytes.Clone(data)
	for at := 0; at < len(out); at += 188 {
		p := out[at : at+188]
		if p[3]&0xc0 != 0 {
			return nil, errors.New("encrypted TS cannot be reclocked")
		}
		pid := uint16(p[1]&0x1f)<<8 | uint16(p[2])
		mode := (p[3] >> 4) & 3
		if shift, ok := state.CCShift[pid]; ok {
			p[3] = p[3]&0xf0 | (p[3]+shift)&15
		}
		pos := 4
		if mode&2 != 0 {
			n := int(p[4])
			if n > 183 || pos+1+n > 188 {
				return nil, errors.New("invalid TS adaptation field")
			}
			pos += n + 1
			if n >= 7 && p[5]&0x10 != 0 && state.ClockShift != 0 {
				clock := uint64(p[6])<<25 | uint64(p[7])<<17 | uint64(p[8])<<9 | uint64(p[9])<<1 | uint64(p[10]>>7)
				clock = (clock + state.ClockShift) % ClockModulo
				p[6], p[7], p[8], p[9] = byte(clock>>25), byte(clock>>17), byte(clock>>9), byte(clock>>1)
				p[10] = (p[10] & 0x7f) | byte(clock&1)<<7
			}
		}
		if mode&1 == 0 || pid == 0x1fff || p[1]&0x40 == 0 || pos+3 > 188 || !bytes.Equal(p[pos:pos+3], []byte{0, 0, 1}) {
			continue
		}
		// The elementary PES header must fit in this packet before editing.
		if pos+9 > 188 {
			return nil, errors.New("PES header crosses TS packet boundary")
		}
		flags := p[pos+7]
		if flags&0xc0 == 0 {
			continue
		}
		if pos+14 > 188 || int(p[pos+8]) < 5 {
			return nil, errors.New("incomplete PTS header")
		}
		if state.ClockShift != 0 {
			pts := (ReadClock(p[pos+9:pos+14]) + state.ClockShift) % ClockModulo
			if err := writeTSClock(p[pos+9:pos+14], pts); err != nil {
				return nil, err
			}
		}
		if flags&0xc0 == 0xc0 {
			if pos+19 > 188 || int(p[pos+8]) < 10 {
				return nil, errors.New("incomplete DTS header")
			}
			if state.ClockShift != 0 {
				dts := (ReadClock(p[pos+14:pos+19]) + state.ClockShift) % ClockModulo
				if err := writeTSClock(p[pos+14:pos+19], dts); err != nil {
					return nil, err
				}
			}
		} else if flags&0xc0 != 0x80 {
			return nil, errors.New("invalid PES timestamp flags")
		}
	}
	return out, nil
}

// PlanReclock may join a real clock/counter reset only when all program
// tables, PID topology and relative A/V clocks remain compatible. Unsupported
// streams are NOT guessed into one file; caller seals the part instead.
func PlanReclock(previous, incoming []byte) ([]byte, *RewriteState, bool) {
	before, e1 := Inspect(previous)
	after, e2 := Inspect(incoming)
	if e1 != nil || e2 != nil || !bytes.Equal(before.pat, after.pat) || !bytes.Equal(before.pmt, after.pmt) || before.pcrPID != after.pcrPID || len(before.firstCC) != len(after.firstCC) {
		return nil, nil, false
	}
	state := &RewriteState{CCShift: make(map[uint16]uint8, len(after.firstCC))}
	for pid, first := range after.firstCC {
		last, ok := before.lastCC[pid]
		if !ok {
			return nil, nil, false
		}
		state.CCShift[pid] = (last + 1 - first) & 15
	}
	if !ValidRewrite(state) {
		return nil, nil, false
	}
	// First attempt: clocks are already continuous, only packet counters reset.
	for _, delta := range []uint64{0, (before.lastPCR + 9000 + ClockModulo - after.FirstPCR) % ClockModulo} {
		state.ClockShift = delta
		candidate, err := ApplyRewrite(incoming, state)
		if err == nil && SeamlessTransition(previous, candidate) {
			// A/V sync is preserved because every clock uses the same delta.
			return candidate, CloneRewrite(state), true
		}
	}
	return nil, nil, false
}

// The caller's validated checkpoint segment is authoritative (not arbitrary
// bytes at the current file EOF). This function has no file-system side effects.
func ValidateReclockContinuity(prev, transformed []byte) error {
	if !SeamlessTransition(prev, transformed) {
		return fmt.Errorf("TS clock or stream topology is incompatible with the previous segment")
	}
	return nil
}
