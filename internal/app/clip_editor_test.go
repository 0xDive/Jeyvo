package app

import (
	"context"
	"encoding/json"
	"math"
	"os/exec"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func TestClipEditorBounds(t *testing.T) {
	for _, c := range []struct {
		at, half float64
		valid    bool
	}{
		{0.25, 0.25, true}, {599.75, 0.25, true}, {300, 300, true},
		{2, 0.1, false}, {2, 3, false}, {599, 2, false}, {300, 301, false},
	} {
		if validClip(clipRequest{At: c.at, Before: c.half, After: c.half, Exact: true}, 600) != c.valid {
			t.Errorf("wrong result for %+v", c)
		}
	}
}

func TestClipEditorExportsSelectedInterval(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe unavailable")
	}
	st, mgr, _, root := deleteFixture(t)
	path := createRecording(t, st, root, "sampleclip", "done", "sample.mp4")[0]
	// The requested start lies between keyframes. Copying streams would
	// pull the preceding seconds into the clip.
	cmd := exec.Command(ffmpeg, "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=6", "-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-c:v", "libx264", "-g", "150", "-c:a", "aac", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	rec := st.read().Recordings[0]
	rec.DurationSeconds = 6
	if err := st.updateRecord(rec); err != nil {
		t.Fatal(err)
	}
	request := clipRequest{At: 3.3, Before: 1.2, After: 1.2, Exact: true}
	body, _ := json.Marshal(request)
	job := jobs.Job{ID: "testclip", RecordID: rec.ID, Kind: jobs.Clip, Body: string(body)}
	if err := mgr.runClip(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	output, err := (&API{store: st}).clipPath(rec, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	info, err := mediaverify.Verify(context.Background(), output, 0)
	if err != nil || math.Abs(info.DurationSeconds-2.4) > 0.1 {
		t.Fatalf("clip duration %.3f, err %v", info.DurationSeconds, err)
	}
}
