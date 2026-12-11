package app

import (
	"context"
	"testing"
	"time"
)

func TestFFmpegProgressParser(t *testing.T) {
	p := parseFFmpegProgress(map[string]string{"out_time_us": "32000000", "speed": "2.5x", "total_size": "1048576"}, 64)
	if p.Seconds != 32 || p.Percent != 50 || p.Speed != "2.5x" || p.Bytes != 1048576 {
		t.Fatalf("unexpected progress %+v", p)
	}
	p = parseFFmpegProgress(map[string]string{"out_time": "00:01:11.50", "speed": "1.2x"}, 0)
	if p.Seconds != 71.5 || p.Percent != 0 {
		t.Fatalf("unexpected duration %+v", p)
	}
}
func TestProgressContext(t *testing.T) {
	var got Progress
	ctx := withFFmpegProgress(context.Background(), 60, func(p Progress) { got = p })
	emitFFmpegProgress(ctx, map[string]string{"out_time_us": "10000000", "speed": "1x"})
	if got.Percent < 16 || got.Percent > 17 || time.Since(got.UpdatedAt) > time.Second {
		t.Fatal(got)
	}
}
