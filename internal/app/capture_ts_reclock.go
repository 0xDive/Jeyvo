package app

import "github.com/0xDive/jeyvo/internal/tsstream"

// The capture checkpoint persists this type without changing its JSON format.
type TSRewriteState = tsstream.RewriteState

const tsClockModulo = tsstream.ClockModulo

func cloneTSRewrite(s *TSRewriteState) *TSRewriteState { return tsstream.CloneRewrite(s) }
func validTSRewrite(s *TSRewriteState) bool            { return tsstream.ValidRewrite(s) }
func applyTSRewrite(data []byte, s *TSRewriteState) ([]byte, error) {
	return tsstream.ApplyRewrite(data, s)
}
func planTSReclock(previous, incoming []byte) ([]byte, *TSRewriteState, bool) {
	return tsstream.PlanReclock(previous, incoming)
}

func readTSClock(data []byte) uint64 { return tsstream.ReadClock(data) }
