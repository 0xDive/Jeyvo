package app

import (
	"testing"
)

func TestHLSSequenceContinuityAndDiscontinuity(t *testing.T) {
	var c segmentContinuity
	for _, seq := range []uint64{100, 101, 103, 103, 104, 108} {
		c.observe(seq)
	}
	if c.missing != 4 {
		t.Fatalf("expected four missing media segments, got %d", c.missing)
	}
	c.reset()
	if n := c.observe(3); n != 0 {
		t.Fatal("new HLS session reported a phantom gap")
	}
	if n := c.observe(4); n != 0 {
		t.Fatal("contiguous segment counted as missing")
	}
}

func TestShortInitialPlaylistIsNotTrimmed(t *testing.T) {
	segs := make([]Segment, 12)
	for i := range segs {
		segs[i] = Segment{Sequence: uint64(i + 1), Duration: 2}
	}
	trimmed := initialLiveWindow(segs)
	if len(trimmed) != 12 {
		t.Fatalf("beginning of new stream was discarded: %d", len(trimmed))
	}
	segs = make([]Segment, 30)
	for i := range segs {
		segs[i] = Segment{Sequence: uint64(i + 1), Duration: 4}
	}
	trimmed = initialLiveWindow(segs)
	if len(trimmed) > 8 || len(trimmed) < 3 {
		t.Fatalf("DVR backlog not trimmed to live edge: %d", len(trimmed))
	}
}
