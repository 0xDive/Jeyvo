package media

// TSGapScan records HLS restart points during the existing codec preflight.
// A video stall with continuous audio must stay on the original timeline.
type TSGapScan struct {
	last         map[uint16]int64
	pat          int64
	video, audio int64
	Cuts         []int64
}

func (s *TSGapScan) observe(pid uint16, video bool, pat, dts int64) {
	if s.last == nil {
		s.last = make(map[uint16]int64)
	}
	prev, seen := s.last[pid]
	s.last[pid] = dts
	delta := dts - prev
	if !seen || delta <= 90000 || pat == 0 {
		return
	}
	if s.pat != pat {
		s.pat, s.video, s.audio = pat, 0, 0
	}
	if video {
		s.video = delta
	} else {
		s.audio = delta
	}
	// 90 kHz MPEG clock. Allow up to 250 ms of packetization skew.
	if s.video > 0 && s.audio > 0 && max(s.video, s.audio)-min(s.video, s.audio) < 22500 {
		if len(s.Cuts) == 0 || pat > s.Cuts[len(s.Cuts)-1] {
			s.Cuts = append(s.Cuts, pat)
		}
	}
}
