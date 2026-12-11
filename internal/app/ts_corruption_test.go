package app

import (
	"errors"
	"os"
	"testing"
)

func TestTSPayloadContinuityAndErrorIndicator(t *testing.T) {
	original, err := os.ReadFile("testdata/valid_mpegts_455.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateTransportSegment(original); err != nil {
		t.Fatalf("valid segment: %v", err)
	}
	var removed []byte
	for i := 188 * 15; i+188 < len(original); i += 188 {
		pkt := original[i : i+188]
		pid := uint16(pkt[1]&0x1f)<<8 | uint16(pkt[2])
		if pid == 256 && pkt[3]&0x10 != 0 {
			removed = append(append([]byte(nil), original[:i]...), original[i+188:]...)
			break
		}
	}
	if len(removed) == 0 {
		t.Fatal("video packet fixture missing")
	}
	if err := validateTransportSegment(removed); !errors.Is(err, errCorruptSegment) {
		t.Fatalf("packet loss undetected: %v", err)
	}
	bad := append([]byte(nil), original...)
	bad[1] |= 0x80
	if err := validateTransportSegment(bad); !errors.Is(err, errCorruptSegment) {
		t.Fatalf("TEI not detected: %v", err)
	}
}
