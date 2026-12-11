package tsstream

import (
	"encoding/json"
	"testing"
)

func TestRewriteStateValidationAndDeepClone(t *testing.T) {
	original := &RewriteState{ClockShift: 9000, CCShift: map[uint16]uint8{0: 3, 256: 4, 4096: 5}}
	if !ValidRewrite(original) {
		t.Fatal("valid transport epoch rejected")
	}
	clone := CloneRewrite(original)
	clone.CCShift[256] = 9
	if original.CCShift[256] != 4 {
		t.Fatal("rewrite clone shares mutable continuity map")
	}
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var restored RewriteState
	if err := json.Unmarshal(raw, &restored); err != nil || !ValidRewrite(&restored) {
		t.Fatalf("persisted rewrite state cannot be restored: %v", err)
	}
	if restored.ClockShift != original.ClockShift {
		t.Fatal("serialized clock changed")
	}
	clone.ClockShift = ClockModulo
	if ValidRewrite(clone) {
		t.Fatal("accepted overflowed 33-bit clock")
	}
	clone.ClockShift = 0
	clone.CCShift[256] = 16
	if ValidRewrite(clone) {
		t.Fatal("accepted impossible 4-bit continuity shift")
	}
	if CloneRewrite(nil) != nil || !ValidRewrite(nil) {
		t.Fatal("nil epoch should need no transform")
	}
}

func TestReclockRejectsMalformedMPEGTS(t *testing.T) {
	malformed := []byte{0x47, 0x40, 0x00, 0x10}
	state := &RewriteState{CCShift: map[uint16]uint8{0: 0, 256: 0, 4096: 0}}
	if _, err := ApplyRewrite(malformed, state); err == nil {
		t.Fatal("malformed segment was rewritten")
	}
	if SeamlessTransition(malformed, malformed) {
		t.Fatal("malformed segments joined")
	}
	if _, _, ok := PlanReclock(malformed, malformed); ok {
		t.Fatal("reclock plan invented for malformed segment")
	}
}
