package tsstream

import (
	"bytes"
	"errors"

	"github.com/0xDive/jeyvo/internal/segments"
)

// The HLS DISCONTINUITY tag is a warning, not a proof that the media clock
// actually changed. Some origins emit redundant tags on CDN switches. Only
// suppress a part boundary when the *actual TS* has identical PSI, continuous
// packet counters, and advancing PCR and elementary-stream decode clocks.
// We deliberately do NOT invent PTS, rewrite PCR, or concatenate mismatched
// encoders. For those cases the existing safe part boundary remains in force.
// The bound avoids allocating up to 128 MiB for an unusual HLS fragment.
const ClockModulo = uint64(1) << 33

type Inspection struct {
	firstCC      map[uint16]uint8
	lastCC       map[uint16]uint8
	pat          []byte
	pmt          []byte
	pmtPID       uint16
	pcrPID       uint16
	actualPCRPID uint16
	FirstPCR     uint64
	lastPCR      uint64
	hasPCR       bool
	FirstDecode  map[uint16]uint64
	lastDecode   map[uint16]uint64
	mediaPIDs    map[uint16]bool
}

// parseOnePSISection deliberately rejects PSI split across packets; that is
// valid MPEG-TS but cannot be positively proven compatible by this fast path.
func parseOnePSISection(pkt []byte, start int) ([]byte, bool) {
	if start >= len(pkt) {
		return nil, false
	}
	pos := start + 1 + int(pkt[start]) // pointer_field, then table_id
	if pos+3 > len(pkt) {
		return nil, false
	}
	length := int(pkt[pos+1]&0x0f)<<8 | int(pkt[pos+2])
	if length < 4 || length > 1021 || pos+3+length > len(pkt) {
		return nil, false
	}
	return append([]byte(nil), pkt[pos:pos+3+length]...), true
}

func parsePATPID(section []byte) (uint16, bool) {
	if len(section) < 16 || section[0] != 0x00 || (section[1]&0x80) == 0 {
		return 0, false
	}
	// One HLS program. Reject multi-program transport streams, as required by HLS.
	var result uint16
	n := 0
	for at := 8; at+4 <= len(section)-4; at += 4 {
		program := uint16(section[at])<<8 | uint16(section[at+1])
		if program == 0 {
			continue
		}
		n++
		result = uint16(section[at+2]&0x1f)<<8 | uint16(section[at+3])
	}
	return result, n == 1
}

func parsePMTPIDs(section []byte) (uint16, map[uint16]bool, bool) {
	if len(section) < 16 || section[0] != 0x02 || (section[1]&0x80) == 0 {
		return 0, nil, false
	}
	pcrPID := uint16(section[8]&0x1f)<<8 | uint16(section[9])
	infoLength := int(section[10]&0x0f)<<8 | int(section[11])
	start := 12 + infoLength
	end := len(section) - 4
	if start > end {
		return 0, nil, false
	}
	streams := make(map[uint16]bool)
	for pos := start; pos < end; {
		if pos+5 > end {
			return 0, nil, false
		}
		pid := uint16(section[pos+1]&0x1f)<<8 | uint16(section[pos+2])
		desc := int(section[pos+3]&0x0f)<<8 | int(section[pos+4])
		if pos+5+desc > end || streams[pid] {
			return 0, nil, false
		}
		streams[pid] = true
		pos += 5 + desc
	}
	return pcrPID, streams, len(streams) > 0 && streams[pcrPID]
}

func ReadClock(p []byte) uint64 {
	return (uint64(p[0]&0x0e) << 29) | (uint64(p[1]) << 22) | (uint64(p[2]&0xfe) << 14) | (uint64(p[3]) << 7) | uint64(p[4]>>1)
}

func Inspect(data []byte) (Inspection, error) {
	var out Inspection
	if err := segments.ValidateTransportSegment(data); err != nil {
		return out, err
	}
	out.firstCC = make(map[uint16]uint8)
	out.lastCC = make(map[uint16]uint8)
	out.FirstDecode = make(map[uint16]uint64)
	out.lastDecode = make(map[uint16]uint64)
	// PAT and PMT can occur after PES in a malformed stream; their presence
	// and the exact section layout are both required before declaring a seam.
	for at := 0; at < len(data); at += 188 {
		p := data[at : at+188]
		pid := uint16(p[1]&0x1f)<<8 | uint16(p[2])
		mode := (p[3] >> 4) & 3
		pos := 4
		if mode&2 != 0 {
			n := int(p[4])
			pos += 1 + n
			if n >= 7 && p[5]&0x10 != 0 && pid != 0x1fff {
				// PCR base is in 90 kHz units (extension is not needed for
				// conservative clock-continuity validation).
				base := uint64(p[6])<<25 | uint64(p[7])<<17 | uint64(p[8])<<9 | uint64(p[9])<<1 | uint64(p[10]>>7)
				if !out.hasPCR {
					out.FirstPCR = base
					out.actualPCRPID = pid
				} else if out.actualPCRPID != pid {
					return out, errors.New("multiple PCR PIDs")
				}
				out.lastPCR = base
				out.hasPCR = true
				if out.pcrPID != 0 && pid != out.pcrPID {
					return out, errors.New("PCR on a non-program PID")
				}
			}
		}
		if mode&1 == 0 || pos >= 188 || pid == 0x1fff {
			continue
		}
		if _, ok := out.firstCC[pid]; !ok {
			out.firstCC[pid] = p[3] & 15
		}
		out.lastCC[pid] = p[3] & 15
		if p[1]&0x40 == 0 {
			continue
		}
		if pid == 0 || (out.pmtPID != 0 && pid == out.pmtPID) {
			section, ok := parseOnePSISection(p, pos)
			if !ok {
				return out, errors.New("PSI section is not in a single TS packet")
			}
			if pid == 0 {
				if out.pat == nil {
					out.pat = section
					found, ok := parsePATPID(section)
					if !ok {
						return out, errors.New("unsupported PAT")
					}
					out.pmtPID = found
				} else if !bytes.Equal(section, out.pat) {
					return out, errors.New("PAT changed within TS segment")
				}
			} else {
				if out.pmt == nil {
					out.pmt = section
				} else if !bytes.Equal(section, out.pmt) {
					return out, errors.New("PMT changed within TS segment")
				}
			}
			continue
		}
		if pos+14 > 188 || !bytes.Equal(p[pos:pos+3], []byte{0, 0, 1}) {
			continue
		}
		flags := p[pos+7]
		var clock uint64
		if flags&0x40 != 0 && pos+19 <= 188 { // PES DTS, which advances on B-frame streams
			clock = ReadClock(p[pos+14 : pos+19])
		} else if flags&0x80 != 0 && pos+14 <= 188 {
			clock = ReadClock(p[pos+9 : pos+14])
		} else {
			continue
		}
		if _, ok := out.FirstDecode[pid]; !ok {
			out.FirstDecode[pid] = clock
		}
		out.lastDecode[pid] = clock
	}
	if len(out.pat) == 0 || len(out.pmt) == 0 || !out.hasPCR {
		return out, errors.New("missing PAT/PMT/PCR")
	}
	pcrPID, mediaPIDs, ok := parsePMTPIDs(out.pmt)
	if !ok || out.pmtPID == 0 || pcrPID == 0x1fff || pcrPID != out.actualPCRPID {
		return out, errors.New("unsupported PMT")
	}
	out.pcrPID = pcrPID
	out.mediaPIDs = mediaPIDs
	if _, ok := out.FirstDecode[pcrPID]; !ok {
		return out, errors.New("missing primary PES decode timestamp")
	}
	return out, nil
}

// Delta is valid only in the positive half of the wraparound interval.
// This supports normal 33-bit PCR/PTS wrap without confusing clock resets.
func forwardClockDelta(before, after uint64, maxTicks uint64) bool {
	delta := (after + ClockModulo - before) % ClockModulo
	return delta > 0 && delta <= maxTicks
}

func SeamlessTransition(prev, new []byte) bool {
	before, e1 := Inspect(prev)
	after, e2 := Inspect(new)
	if e1 != nil || e2 != nil || !bytes.Equal(before.pat, after.pat) || !bytes.Equal(before.pmt, after.pmt) || before.pcrPID != after.pcrPID {
		return false
	}
	if !forwardClockDelta(before.lastPCR, after.FirstPCR, 2*90000) {
		return false
	}
	for pid, cc := range after.firstCC {
		if old, ok := before.lastCC[pid]; !ok || cc != (old+1)&15 {
			return false
		}
	}
	for pid := range before.mediaPIDs {
		old, oldOK := before.lastDecode[pid]
		next, nextOK := after.FirstDecode[pid]
		if !oldOK || !nextOK || !forwardClockDelta(old, next, 5*90000) {
			return false
		}
	}
	return true
}
