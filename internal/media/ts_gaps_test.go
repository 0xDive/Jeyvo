package media

import "testing"

func TestTSGapNeedsMatchingAudioAndVideo(t *testing.T) {
	for _, tc := range []struct {
		name           string
		audioJump, pat int64
		want           int
	}{
		{"both", 24*90000 + 1920, 188, 1},
		{"video only", 1920, 188, 0},
		{"different jumps", 6 * 90000, 188, 0},
		{"different segments", 24 * 90000, 376, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s TSGapScan
			s.observe(1, true, 0, 0)
			s.observe(2, false, 0, 0)
			s.observe(1, true, 188, 24*90000+1500)
			s.observe(2, false, tc.pat, tc.audioJump)
			if len(s.Cuts) != tc.want {
				t.Fatalf("cuts %v", s.Cuts)
			}
		})
	}
}
