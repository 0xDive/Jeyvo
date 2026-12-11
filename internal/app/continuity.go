package app

import "context"

// segmentContinuity measures missing HLS sequence numbers *after* capture has
// started. Known ad segments also advance the cursor, so a filtered ad does
// not count as a network loss.
type segmentContinuity struct {
	started        bool
	last           uint64
	missing        uint64
	retries        uint64
	recovered      uint64
	pendingMissing uint64                     // known losses still to be indexed at the next committed video frame
	onCommitted    func(Segment, int, uint64) // optional capture index hook; invoked only after durable checkpoint
	// Only the recording manager supplies this callback: renewed signed URLs
	// can be adopted by the same open writer instead of rotating the file.
	refreshStream func(context.Context) (StreamInfo, error)
	onURLRenewed  func() // renewal counter/status, after a usable URL is acquired
	// The same capture worker has already fsynced these bytes. Avoid an
	// expensive full 80 GiB TS scan during an ordinary 401/CDN reconnect;
	// cross-process recovery still validates the entire committed prefix.
	fastResumePath  string
	fastResumeBytes int64
}

func (t *segmentContinuity) reset()                    { *t = segmentContinuity{} }
func (t *segmentContinuity) observe(seq uint64) uint64 { return t.advance(seq, true) }

// Advertisements advance the source sequence cursor, but cannot consume a
// media gap: the gap belongs on the next frame that really made it to disk.
func (t *segmentContinuity) observeAd(seq uint64) uint64 { return t.advance(seq, false) }

func (t *segmentContinuity) advance(seq uint64, committedMedia bool) uint64 {
	skipped := uint64(0)
	if !t.started {
		t.started = true
		t.last = seq
	} else if seq > t.last {
		if seq-t.last > 1 {
			gap := seq - t.last - 1
			t.missing += gap
			t.pendingMissing += gap
		}
		t.last = seq
	}
	if committedMedia {
		skipped = t.pendingMissing
		t.pendingMissing = 0
	}
	return skipped
}

// One retry-exhausted descriptor was actually advertised by the media playlist
// but could not be downloaded. Count it just once. Never append later bytes
// before this descriptor is either recovered or explicitly abandoned.
func (t *segmentContinuity) abandon(seq uint64) uint64 {
	if !t.started {
		t.started = true
		t.last = seq
		t.missing++
		t.pendingMissing++
		return 1
	}
	if seq <= t.last {
		return 0
	}
	lost := seq - t.last
	t.last = seq
	t.missing += lost
	t.pendingMissing += lost
	return lost
}

// Recording a new live broadcast should not throw away its first 20–30
// seconds. On long-running DVR streams, keep a short live-edge window instead.
func initialLiveWindow(in []Segment) []Segment {
	if len(in) <= 3 {
		return in
	}
	var sum float64
	for _, s := range in {
		sum += s.Duration
	}
	if sum <= 30 {
		return in
	}
	start := len(in) - 1
	sum = 0
	for i := len(in) - 1; i >= 0 && len(in)-i <= 8; i-- {
		start = i
		sum += in[i].Duration
		if sum >= 14 && len(in)-start >= 3 {
			break
		}
	}
	if len(in)-start < 3 {
		start = len(in) - 3
	}
	return in[start:]
}
