package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func ffmpegTestVideo(t *testing.T, path string, brokenClock bool) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg is not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe is not installed")
	}
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x90:rate=25:duration=3"}
	if brokenClock {
		args = append(args, "-vf", `setpts=PTS+10/TB*gte(T\,1.5)`)
	}
	args = append(args, "-c:v", "mpeg4", "-q:v", "4", "-fps_mode", "passthrough", "-an", "-y", path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("create test movie: %s: %v", out, err)
	}
}

func TestQueueRepairSingleMP4AndRejectUnsafeInputs(t *testing.T) {
	st, mgr, srv, root := deleteFixture(t)
	input := filepath.Join(root, "some", "broken.mp4")
	if err := os.MkdirAll(filepath.Dir(input), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("FAKE damaged MP4"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "damaged-mp4", Name: "Макс", Status: "incomplete", DurationSeconds: 4*3600 + 41*60 + 8, Files: []Part{{Path: input, Bytes: 16}}}); err != nil {
		t.Fatal(err)
	}
	code, body := requestLibrary44(t, srv.URL, "POST", "/api/recordings/damaged-mp4/recover", `{"encoder":"copy"}`)
	if code != 202 {
		t.Fatalf("single MP4 repair rejected HTTP %d: %+v", code, body)
	}
	if len(mgr.queue.List()) != 1 || mgr.queue.List()[0].Kind != jobs.Repair {
		t.Fatal("repair not queued")
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recordings/damaged-mp4/recover", `{"encoder":"hevc_nvenc"}`); code != 409 {
		t.Fatal("single MP4 must reject unexpected encoders")
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recordings/damaged-mp4/recover", `{"encoder":"copy"}`); code != 409 {
		t.Fatal("duplicate active repair was accepted")
	}
}

func TestRepairSingleMP4RejectsDriftWithoutReplacingOriginal(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "broken.mp4")
	dest := filepath.Join(dir, "broken - repaired.mp4")
	ffmpegTestVideo(t, source, true)
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// Capture was 60 seconds, source contains just 3 seconds of frames with
	// a timestamp gap. Copy cannot produce a complete 60-second recording.
	_, _, _, err = remuxSingleMP4(context.Background(), source, dest, "copy", 60)
	if err == nil {
		t.Fatal("copy mode falsely accepted incomplete video")
	}
	if _, e := os.Lstat(dest); !os.IsNotExist(e) {
		t.Fatal("rejected output was published")
	}
	after, e := os.ReadFile(source)
	if e != nil || string(before) != string(after) {
		t.Fatal("original was modified")
	}
}

func TestRepairSingleMP4CanSalvageFramesAndLabelsPartial(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	source := filepath.Join(root, "some", "broken.mp4")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	ffmpegTestVideo(t, source, true)
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "partial-mp4", Name: "Макс", Status: "incomplete", DurationSeconds: 60, Files: []Part{{Path: source, Bytes: int64(len(before))}}}); err != nil {
		t.Fatal(err)
	}
	err = mgr.repairRecord(context.Background(), jobs.Job{RecordID: "partial-mp4", Body: `{"encoder":"libx264"}`})
	if err != nil {
		t.Fatalf("H.264 salvage failed: %v", err)
	}
	rec := st.read().Recordings[0]
	if !rec.RecoveryPartial || rec.Status != "incomplete" {
		t.Fatalf("partial salvage mislabeled: %+v", rec)
	}
	if rec.Verification.DurationSeconds < 2.5 || rec.Verification.DurationSeconds > 3.5 {
		t.Fatalf("timestamp normalization failed: %+v", rec.Verification)
	}
	if rec.DurationSeconds != 60 {
		t.Fatal("captured length overwritten")
	}
	if len(rec.Files) != 1 || len(rec.SourceFiles) != 1 || rec.SourceFiles[0].Path != source {
		t.Fatalf("original not tracked: %+v", rec)
	}
	if !strings.Contains(rec.Reason, "Частичное") {
		t.Fatal("user not warned about missing frames")
	}
	after, e := os.ReadFile(source)
	if e != nil || string(before) != string(after) {
		t.Fatal("source contents changed")
	}
	if _, err := os.Stat(rec.Files[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestRepairArchiveDoesNotFollowLinks(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "capture.mp4")
	if err := os.WriteFile(original, []byte("something"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.ts")
	if err := os.WriteFile(outside, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "capture - sources")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "source 01.ts")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := archivedRepairParts(Record{}, original, root); err == nil {
		t.Fatal("archived symlink accepted")
	}
}

func TestRepairMP4PrefersArchivedTSSegments(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, e := exec.LookPath("ffprobe"); e != nil {
		t.Skip("FFprobe unavailable")
	}
	st, mgr, _, root := deleteFixture(t)
	original := filepath.Join(root, "archive", "broken.mp4")
	folder := filepath.Join(root, "archive", "broken - sources")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	// Deliberately unreadable original, proving sources take priority.
	if err := os.WriteFile(original, []byte("unreadable MP4"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(folder, "source 01.ts")
	if err := os.WriteFile(part, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "from-archive", Name: "Archive", Status: "incomplete", DurationSeconds: 2, Files: []Part{{Path: original, Bytes: 14}}}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.repairRecord(context.Background(), jobs.Job{RecordID: "from-archive", Body: `{"encoder":"copy"}`}); err != nil {
		t.Fatal(err)
	}
	rec := st.read().Recordings[0]
	if len(rec.Files) != 1 || rec.Files[0].Path == original || rec.RecoveryPartial {
		t.Fatalf("wrong repair output: %+v", rec)
	}
	if len(rec.SourceFiles) != 2 {
		t.Fatalf("archived part and broken original not tracked: %+v", rec.SourceFiles)
	}
	if rec.Verification.DurationSeconds < 1.5 || rec.Verification.DurationSeconds > 3.0 {
		t.Fatalf("bad repaired timeline: %+v", rec.Verification)
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatal("archived original disappeared", err)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal("broken MP4 disappeared", err)
	}
}

func TestRepairDoesNotOverwriteExistingRepairedFile(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	original := filepath.Join(root, "channel", "movie.mp4")
	if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "channel", "movie - repaired.mp4")
	if err := os.WriteFile(output, []byte("DO NOT REPLACE"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "collision", Status: "incomplete", Files: []Part{{Path: original, Bytes: 6}}}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.repairRecord(context.Background(), jobs.Job{RecordID: "collision", Body: `{"encoder":"copy"}`}); err == nil {
		t.Fatal("collision accepted")
	}
	data, err := os.ReadFile(output)
	if err != nil || string(data) != "DO NOT REPLACE" {
		t.Fatal("existing output was modified")
	}
}

func TestRepairSingleMP4SalvagesAACAudio(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, e := exec.LookPath("ffprobe"); e != nil {
		t.Skip("FFprobe unavailable")
	}
	root := t.TempDir()
	original := filepath.Join(root, "broken-audio.mp4")
	output := filepath.Join(root, "broken-audio - repaired.mp4")
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x90:rate=25:duration=3",
		"-f", "lavfi", "-i", "sine=frequency=500:duration=3", "-vf", `setpts=PTS+10/TB*gte(T\,1.5)`,
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k", "-fps_mode:v:0", "passthrough", "-y", original}
	if msg, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("generate sample: %v: %s", err, msg)
	}
	_, result, partial, err := remuxSingleMP4(context.Background(), original, output, "libx264", 60)
	if err != nil {
		t.Fatal(err)
	}
	if !partial || result.AudioCodec != "aac" || result.VideoCodec != "h264" {
		t.Fatalf("audio/video salvage corrupted: partial %t %+v", partial, result)
	}
	if result.DurationSeconds < 2.5 || result.DurationSeconds > 3.5 {
		t.Fatalf("audio/video timeline not restored: %f", result.DurationSeconds)
	}
}

func TestArchivedRepairRefusesMixedFormatsWithoutTouchingSources(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "stream.mp4")
	folder := filepath.Join(root, "stream - sources")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	inputs := []string{filepath.Join(folder, "part-0001.ts"), filepath.Join(folder, "part-0001.mp4")}
	for _, input := range inputs {
		if err := os.WriteFile(input, []byte(strings.Repeat("x", 1200)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if paths, err := archivedRepairParts(Record{}, original, root); err == nil {
		t.Fatalf("mixed TS/MP4 sources accepted for repair: %v", paths)
	}
	for _, input := range inputs {
		if data, err := os.ReadFile(input); err != nil || len(data) != 1200 {
			t.Fatalf("rejected archive modified original %s: %v", input, err)
		}
	}
}
