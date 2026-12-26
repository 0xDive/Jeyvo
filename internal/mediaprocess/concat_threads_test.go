package mediaprocess

import "testing"

func TestConcatDecoderThreads(t *testing.T) {
	for _, tc := range []struct{ inputs, cpus, limit, want int }{
		{1, 12, 0, 0}, {1, 12, 6, 6}, {7, 12, 0, 4}, {7, 12, 6, 1}, {64, 12, 0, 1}, {3, 2, 0, 2},
	} {
		if got := concatDecoderThreads(tc.inputs, tc.cpus, tc.limit); got != tc.want {
			t.Errorf("%+v: got %d", tc, got)
		}
	}
}
