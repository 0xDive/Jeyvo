package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func makeMacFixture456(t *testing.T, path string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25:duration=2.5", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=2.5", "-c:v", "mpeg4", "-q:v", "3", "-c:a", "aac", "-shortest", "-y", path}
	if output, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, output)
	}
}

func TestMacCompatibilityAPIAndStrictQueue(t *testing.T) {
	store, mgr, srv, root := deleteFixture(t)
	dir := filepath.Join(root, "samples")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "recording.mp4")
	makeMacFixture456(t, source)
	st, _ := os.Stat(source)
	if err := store.addRecord(Record{ID: "mac456", Name: "Nelyaray", Status: "done", Files: []Part{{Path: source, Bytes: st.Size()}}}); err != nil {
		t.Fatal(err)
	}
	code, data := requestLibrary44(t, srv.URL, "GET", "/api/recordings/mac456/mac-compat", "")
	if code != 200 || data["status"] != "recode_suggested" {
		t.Fatalf("GET: %d %+v", code, data)
	}
	if _, found := data["path"]; found {
		t.Fatal("exposed local filesystem path")
	}
	code, _ = requestLibrary44(t, srv.URL, "GET", "/api/recordings/%2e%2e/mac-compat", "")
	if code == 200 {
		t.Fatal("path traversal accepted")
	}
	code, data = requestLibrary44(t, srv.URL, "POST", "/api/recordings/mac456/recover", `{"encoder":"mac_h264"}`)
	if code != 202 {
		t.Fatalf("queue: %d %+v", code, data)
	}
	queued := mgr.queue.List()
	if len(queued) != 1 || queued[0].Kind != jobs.Repair || !strings.Contains(queued[0].Body, "mac_h264") {
		t.Fatalf("unexpected jobs: %+v", queued)
	}
	if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/recordings/mac456/recover", `{"encoder":"mac_h264"}`); code != 409 {
		t.Fatal("duplicate accepted")
	}
}

func TestMacCPUCompatibilityVersionPreservesOriginal(t *testing.T) {
	store, mgr, _, root := deleteFixture(t)
	directory := filepath.Join(root, "sample")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(directory, "movie.mp4")
	makeMacFixture456(t, source)
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.addRecord(Record{ID: "mac-output456", Name: "Nelyaray", Status: "done", DurationSeconds: 2.5, Files: []Part{{Path: source, Bytes: int64(len(before))}}}); err != nil {
		t.Fatal(err)
	}
	if err = mgr.repairRecord(context.Background(), jobs.Job{RecordID: "mac-output456", Body: `{"encoder":"mac_h264"}`}); err != nil {
		t.Fatal(err)
	}
	record := store.read().Recordings[0]
	if len(record.Files) != 1 || !strings.HasSuffix(record.Files[0].Path, " - macOS H264.mp4") || len(record.SourceFiles) != 1 || record.SourceFiles[0].Path != source {
		t.Fatalf("not tracked properly: %+v", record)
	}
	if record.Verification.Status != "verified" || record.RecoveryPartial || !strings.Contains(record.Reason, "macOS") {
		t.Fatalf("wrong verification: %+v", record)
	}
	after, err := os.ReadFile(source)
	if err != nil || string(after) != string(before) {
		t.Fatal("original mutated")
	}
	if _, err = mediaverify.InspectMacCompatibility(context.Background(), record.Files[0].Path); err != nil {
		t.Fatal(err)
	}
	if err = mgr.repairRecord(context.Background(), jobs.Job{RecordID: "mac-output456", Body: `{"encoder":"mac_h264"}`}); err == nil {
		t.Fatal("double-encoded macOS output")
	}
}

func TestMacRepairRefusesExistingDestination(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "video.mp4")
	makeMacFixture456(t, source)
	target := filepath.Join(dir, "video - macOS H264.mp4")
	if err := os.WriteFile(target, []byte("valuable file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := remuxSingleMP4(context.Background(), source, target, "mac_h264", 2.5); err == nil {
		t.Fatal("overwrote an existing output")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "valuable file" {
		t.Fatal("destination changed")
	}
}

// The lossless QuickTime path must remux *the selected MP4*, not silently
// substitute an older TS archive that happens to exist next to it.
func TestQuickTimeCopyUsesSelectedMP4AndKeepsSources(t *testing.T) {
	st, mgr, _, root := deleteFixture(t)
	sub := filepath.Join(root, "stream")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sub, "normal.mp4")
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	ffmpeg := exec.Command("ffmpeg", "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25:duration=2", "-f", "lavfi", "-i", "sine=frequency=300:duration=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source)
	if output, err := ffmpeg.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, output)
	}
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// This archive is deliberately malformed; mac_copy must ignore it.
	oldFolder := filepath.Join(sub, "normal - sources")
	if err := os.MkdirAll(oldFolder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldFolder, "junk.ts"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "mac-copy456", Name: "Nelyaray", Status: "done", DurationSeconds: 2, Files: []Part{{Path: source, Bytes: int64(len(before))}}}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.repairRecord(context.Background(), jobs.Job{RecordID: "mac-copy456", Body: `{"encoder":"mac_copy"}`}); err != nil {
		t.Fatal(err)
	}
	updated := st.read().Recordings[0]
	if len(updated.Files) != 1 || !strings.HasSuffix(updated.Files[0].Path, " - quicktime-remux.mp4") || len(updated.SourceFiles) != 1 || updated.SourceFiles[0].Path != source {
		t.Fatalf("unexpected result: %+v", updated)
	}
	if data, err := os.ReadFile(source); err != nil || string(data) != string(before) {
		t.Fatal("original changed")
	}
	if _, err := mediaverify.InspectMacCompatibility(context.Background(), updated.Files[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestQuickTimeCopyRejectsNonH264ProfileWithoutPublishing(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "mpeg4.mp4")
	makeMacFixture456(t, source)
	dest := filepath.Join(dir, "mpeg4 - quicktime-remux.mp4")
	if _, _, _, err := remuxSingleMP4(context.Background(), source, dest, "mac_copy", 2.5); err == nil {
		t.Fatal("mpeg4 mislabeled QuickTime compatible")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("invalid output published: %v", err)
	}
}
