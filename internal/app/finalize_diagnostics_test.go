package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func checkpointedFixture4630(t *testing.T, stem, ext string, payload, init []byte) Part {
	t.Helper()
	dir := workDirFor(stem)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "part-0001"+ext+".part")
	complete := append(append([]byte{}, init...), payload...)
	if err := os.WriteFile(path, complete, 0600); err != nil {
		t.Fatal(err)
	}
	part := Part{Path: path, Bytes: int64(len(complete)), Duration: 1}
	if err := saveSegmentCheckpoint(path, part, 1, 100, 0, payload); err != nil {
		t.Fatal(err)
	}
	return part
}

func TestSealPendingTSAfterOffline404PreservesCommittedBytes(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "Макс")
	raw, err := os.ReadFile("../media/testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := checkpointedFixture4630(t, stem, ".ts", raw, nil)
	// An entirely packet-aligned crash tail is still not committed.
	f, err := os.OpenFile(part.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(raw[:188]); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	published, err := publishCommittedCaptureSource(stem, 1, part.Path)
	if err != nil {
		t.Fatal(err)
	}

	rec := Record{OutputStem: stem, Files: []Part{part}, CaptureEndState: "done"}
	if err := prepareCaptureForFinalization(context.Background(), &rec); err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(rec.Files[0].Path, ".part") {
		t.Fatal("offline capture was not sealed")
	}
	if rec.Files[0].Bytes != int64(len(raw)) || rec.Bytes != int64(len(raw)) {
		t.Fatalf("unconfirmed tail was published: %+v", rec)
	}
	saved, err := os.ReadFile(rec.Files[0].Path)
	if err != nil || !bytes.Equal(saved, raw) {
		t.Fatalf("committed content changed: %v", err)
	}
	pub, err := os.Lstat(published)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := os.Lstat(rec.Files[0].Path)
	if err != nil || !os.SameFile(pub, sealed) {
		t.Fatalf("visible source alias became invalid: %v", err)
	}
	if _, err := loadSegmentCheckpoint(rec.Files[0].Path); err != nil {
		t.Fatalf("checkpoint disappeared on seal: %v", err)
	}
	if err := prepareCaptureForFinalization(context.Background(), &rec); err != nil {
		t.Fatalf("seal must be idempotent: %v", err)
	}
}

func TestPendingFMP4FinalizationUsesAuthenticatedInit(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "Макс-fMP4")
	raw, err := os.ReadFile("../media/testdata/fmp4_avc_aac.mp4")
	if err != nil {
		t.Fatal(err)
	}
	const initLength = 1269
	part := checkpointedFixture4630(t, stem, ".mp4", raw[initLength:], raw[:initLength])
	rec := Record{OutputStem: stem, Files: []Part{part}}
	if err := prepareCaptureForFinalization(context.Background(), &rec); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(rec.Files[0].Path)
	if err != nil || !bytes.Equal(saved, raw) {
		t.Fatalf("fMP4 source changed: %v", err)
	}
	if !strings.HasSuffix(rec.Files[0].Path, ".mp4") {
		t.Fatal("expected sealed fMP4")
	}
}

func TestInvalidCheckpointPreservesMediaAndJournal(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "Макс-corrupted")
	raw, err := os.ReadFile("../media/testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := checkpointedFixture4630(t, stem, ".ts", raw, nil)
	if err := os.WriteFile(part.Path, append([]byte{0x00}, raw[1:]...), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{OutputStem: stem, Files: []Part{part}}
	if err := prepareCaptureForFinalization(context.Background(), &rec); err == nil {
		t.Fatal("damaged media was sealed")
	}
	if _, err := os.Stat(part.Path); err != nil {
		t.Fatalf("unsafe source was removed: %v", err)
	}
	if _, err := os.Stat(checkpointFile(part.Path)); err != nil {
		t.Fatalf("checkpoint was removed: %v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(part.Path, ".part")); !os.IsNotExist(err) {
		t.Fatalf("untrusted bytes published: %v", err)
	}
}

func TestFallbackDoesNotOrphanCheckpointOnInvalidPendingFile(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "Макс-keep")
	part := Part{Path: filepath.Join(workDirFor(stem), "part-0001.ts.part"), Bytes: 500}
	if err := os.MkdirAll(filepath.Dir(part.Path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part.Path, bytes.Repeat([]byte{0x47}, 500), 0600); err != nil {
		t.Fatal(err)
	}
	checkpoint := checkpointFile(part.Path)
	if err := os.MkdirAll(filepath.Dir(checkpoint), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "diag4630", Name: "Макс", OutputStem: stem, outputStem: stem, Files: []Part{part}}
	manager, _ := mkFinalizationTestManager(t, rec)
	manager.fallbackParts(&rec, Settings{}, context.Canceled)
	if rec.Files[0].Path != part.Path {
		t.Fatal("partial file was moved without its checkpoint")
	}
	if _, err := os.Stat(part.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(checkpoint); err != nil {
		t.Fatal(err)
	}
}

func TestCopyPreflightIncludesBoundedFFprobeFailure(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	path := filepath.Join(t.TempDir(), "чувствительный путь.mp4")
	if err := os.WriteFile(path, bytes.Repeat([]byte("invalid"), 400), 0600); err != nil {
		t.Fatal(err)
	}
	err = mediaverify.CheckCopyCompatibility(context.Background(), ffmpeg, []string{path})
	if err == nil {
		t.Fatal("corrupt source was accepted")
	}
	got := err.Error()
	if !strings.Contains(got, "часть 1") || !strings.Contains(got, "Invalid data") && !strings.Contains(got, "moov atom not found") {
		t.Fatalf("FFprobe stderr was discarded: %s", got)
	}
	if strings.Contains(got, path) {
		t.Fatalf("private filesystem path leaked into error: %q", got)
	}
}

func TestSourceDiagnosticsReportsPendingAndCheckpointWithoutPaths(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "secret-folder")
	raw, err := os.ReadFile("../media/testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := checkpointedFixture4630(t, stem, ".ts", raw, nil)
	rows := recordSourceDiagnostics(Record{Files: []Part{part}})
	if len(rows) != 1 || rows[0]["pending"] != true || rows[0]["checkpoint_state"] != "tail_digest_verified" {
		t.Fatalf("incomplete diagnostics: %+v", rows)
	}
	if strings.Contains(fmt.Sprint(rows), stem) || strings.Contains(fmt.Sprint(rows), part.Path) {
		t.Fatalf("diagnostics leaked filesystem paths: %+v", rows)
	}
}

// Reproduces the November 4 timeline: a checkpointed network pause followed
// by a platform-confirmed end, without an additional live media segment.
func TestFinalizeAfterHTTP404OfflineConfirmation(t *testing.T) {
	requireVideoTools(t)
	root := t.TempDir()
	stem := filepath.Join(root, "Макс - завершён")
	raw, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := checkpointedFixture4630(t, stem, ".ts", raw, nil)
	rec := Record{ID: newID(), Name: "Макс", Status: "finalizing", CaptureEndState: "done", OutputStem: stem, outputStem: stem, Files: []Part{part}, StartedAt: time.Now(), Bytes: part.Bytes, DurationSeconds: part.Duration}
	m, _ := mkFinalizationTestManager(t, rec)
	settings := defaultSettings(root)
	settings.VideoMode = VideoCopy
	settings.OutputContainer = "mp4"
	if err := m.finalizeRecordingContext(context.Background(), &rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.RemuxErrors) != 0 || len(rec.Files) != 1 || rec.Files[0].Path != stem+".mp4" {
		t.Fatalf("offline handoff still failed: %+v", rec)
	}
	if st, err := os.Stat(stem + ".mp4"); err != nil || st.Size() < 1024 {
		t.Fatalf("missing final file: %v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(part.Path, ".part")); err == nil {
		// The sealed source is kept in the source folder, so its old path may
		// have been cleaned after durable completion. It must not remain as
		// a second untracked writable capture target.
		t.Log("sealed source kept alongside final MP4")
	}
}

func TestSeparatedTracksSealBothBeforeBackgroundMux(t *testing.T) {
	requireVideoTools(t)
	stem := filepath.Join(t.TempDir(), "Макс-separated")
	video, err := os.ReadFile("../media/testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := checkpointedFixture4630(t, stem, ".ts", video, nil)
	audioPath := filepath.Join(t.TempDir(), "audio.aac")
	output, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-i", "../media/testdata/avc_aac.ts", "-vn", "-c:a", "copy", "-f", "adts", audioPath).CombinedOutput()
	if err != nil {
		t.Skipf("cannot create AAC fixture: %v %s", err, output)
	}
	audio, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = checkpointedFixture4630(t, stem+".audio", ".aac", audio, nil)
	rec := Record{ID: newID(), OutputStem: stem, SourceHasSeparateAudio: true, Files: []Part{part}}
	if err := prepareCaptureForFinalization(context.Background(), &rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Files) != 1 || !strings.HasSuffix(rec.Files[0].Path, "-mux.mp4") {
		t.Fatalf("separated tracks were not muxed: %+v", rec.Files)
	}
	if _, err := os.Stat(rec.Files[0].Path); err != nil {
		t.Fatal(err)
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", rec.Files[0].Path).CombinedOutput()
	if err != nil || !bytes.Contains(probe, []byte("video")) || !bytes.Contains(probe, []byte("audio")) {
		t.Fatalf("missing track in muxed MP4: %v %s", err, probe)
	}
}
