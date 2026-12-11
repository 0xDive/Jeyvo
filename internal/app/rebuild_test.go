package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

// Previously, a failed finalization could leave a .mp4 at the original
// destination, blocking all attempts to rebuild the nine saved parts.
// The new command must never overwrite that original.
func TestRebuildWithExistingOutputRetainsOriginals(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe unavailable")
	}
	st, mgr, _, root := deleteFixture(t)
	stem := filepath.Join(root, "channel", "2026-10-24", "capture")
	folder := stem + " - parts"
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(folder, "часть 01.mp4")
	second := filepath.Join(folder, "часть 02.mp4")
	out, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-threads:v", "2", "-y", first).CombinedOutput()
	if err != nil {
		t.Skipf("H.264 fixture unavailable: %v, %s", err, out)
	}
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, data, 0600); err != nil {
		t.Fatal(err)
	}
	old := []byte("ORIGINAL MP4 MUST REMAIN UNCHANGED")
	if err := os.WriteFile(stem+".mp4", old, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "rebuild4601", Name: "Макс", Status: "incomplete", CaptureEndState: "done", DurationSeconds: 4, OutputStem: stem,
		Files: []Part{{Path: first, Bytes: int64(len(data))}, {Path: second, Bytes: int64(len(data))}}}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	job := jobs.Job{RecordID: rec.ID, Body: `{"encoder":"copy","profile":"balanced"}`}
	if err := mgr.repairRecord(context.Background(), job); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	after, err := os.ReadFile(stem + ".mp4")
	if err != nil || string(after) != string(old) {
		t.Fatalf("original was changed: %v", err)
	}
	rebuilt := stem + " - rebuilt.mp4"
	if _, err := os.Stat(rebuilt); err != nil {
		t.Fatalf("rebuilt output missing: %v", err)
	}
	for _, part := range []string{first, second} {
		if _, err := os.Stat(part); err != nil {
			t.Fatalf("source removed: %v", err)
		}
	}
	updated := st.read().Recordings[0]
	if len(updated.Files) != 1 || updated.Files[0].Path != rebuilt || len(updated.SourceFiles) != 2 {
		t.Fatalf("unexpected record metadata: %+v", updated)
	}
}
