package capturestore

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeLegacyTS(t *testing.T, path string) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := syntheticTS(3)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRecoverLegacyTSWithoutReplacingAnotherFile(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "record")
	pending := TSPath(stem, 1)
	content := writeLegacyTS(t, pending)
	finished := strings.TrimSuffix(pending, ".part")
	other := []byte("some other recording")
	if err := os.WriteFile(finished, other, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RepairLegacyPart(pending); err == nil {
		t.Fatal("must not replace an existing finished recording")
	}
	got, err := os.ReadFile(finished)
	if err != nil || !bytes.Equal(got, other) {
		t.Fatal("unrelated recording was overwritten", err)
	}
	got, err = os.ReadFile(pending)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatal("pending input was altered", err)
	}
	if err := os.Remove(finished); err != nil {
		t.Fatal(err)
	}
	result, err := RecoverPersistedPart(pending)
	if err != nil || result != finished {
		t.Fatalf("legacy recovery: %q %v", result, err)
	}
	got, err = os.ReadFile(finished)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatal("legacy recovery produced different bytes", err)
	}
}

func TestRecoverLegacyMP4AndRejectIncompleteBox(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "record")
	dir := WorkDir(stem)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	box := func(kind string, payload []byte) []byte {
		buf := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(buf[:4], uint32(len(buf)))
		copy(buf[4:8], kind)
		copy(buf[8:], payload)
		return buf
	}
	valid := append(box("ftyp", []byte("isom")), box("mdat", []byte("sample"))...)
	pending := filepath.Join(dir, "part-0001.mp4.part")
	if err := os.WriteFile(pending, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverPersistedPart(pending); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(dir, "part-0002.mp4.part")
	truncated := valid[:len(valid)-1]
	if err := os.WriteFile(broken, truncated, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverPersistedPart(broken); err == nil {
		t.Fatal("incomplete legacy MP4 became a completed part")
	}
	still, err := os.ReadFile(broken)
	if err != nil || !bytes.Equal(still, truncated) {
		t.Fatal("invalid legacy media was modified", err)
	}
}

func TestFindRecoveredPartsPreservesMetadataAndSequence(t *testing.T) {
	stem, pending, committed := createCheckpointedTS(t)
	dir := WorkDir(stem)
	second := filepath.Join(dir, "part-0002.ts")
	writeLegacyTS(t, second)
	// Names that merely start with part- must not be adopted as video.
	for _, name := range []string{"part-other.ts", "part-0003.txt", "part-0004.ts.backup"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not media"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	parts := FindRecoveredParts(stem, []Part{{Path: pending, Duration: 99, BoundaryReason: "hls_discontinuity"}})
	if len(parts) != 2 || filepath.Base(parts[0].Path) != "part-0001.ts" || filepath.Base(parts[1].Path) != "part-0002.ts" {
		t.Fatalf("unexpected recovered sequence: %+v", parts)
	}
	if parts[0].Bytes != int64(len(committed)) || parts[0].Duration != 3.5 || parts[0].BoundaryReason != "hls_discontinuity" {
		t.Fatalf("checkpoint or original metadata lost: %+v", parts[0])
	}
	actual, err := os.ReadFile(parts[0].Path)
	if err != nil || !bytes.Equal(actual, committed) {
		t.Fatal("uncommitted tail became published", err)
	}
}

func TestFindRecoveredPartsSkipsCorruptedCheckpointAndPreservesPending(t *testing.T) {
	stem, pending, _ := createCheckpointedTS(t)
	original, err := os.ReadFile(pending)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CheckpointPath(pending), []byte(`{"version":999}`), 0600); err != nil {
		t.Fatal(err)
	}
	if parts := FindRecoveredParts(stem, []Part{{Path: pending}}); len(parts) != 0 {
		t.Fatalf("corrupt checkpoint accepted: %+v", parts)
	}
	actual, err := os.ReadFile(pending)
	if err != nil || !bytes.Equal(original, actual) {
		t.Fatal("corrupt source was changed or removed", err)
	}
}

func TestFindRecoveredPartsHandlesAlreadySealedPath(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "record")
	finished := strings.TrimSuffix(TSPath(stem, 1), ".part")
	media := writeLegacyTS(t, finished)
	listed := []Part{{Path: finished + ".part", Duration: 7.5, BoundaryReason: "container_changed"}}
	parts := FindRecoveredParts(stem, listed)
	if len(parts) != 1 || parts[0].Path != finished || parts[0].Bytes != int64(len(media)) || parts[0].Duration != 7.5 || parts[0].BoundaryReason != "container_changed" {
		t.Fatalf("sealed capture not recovered idempotently: %+v", parts)
	}
}

func TestFindRecoveredPartsDoesNotTraverseSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	stem := filepath.Join(t.TempDir(), "record")
	dir := WorkDir(stem)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "part-0001.ts")
	writeLegacyTS(t, outsideFile)
	if err := os.Symlink(outside, dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if parts := FindRecoveredParts(stem, nil); len(parts) != 0 {
		t.Fatalf("followed symlinked working directory: %+v", parts)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "part-0002.ts")
	if err := os.Symlink(outsideFile, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if parts := FindRecoveredParts(stem, []Part{{Path: link}}); len(parts) != 0 {
		t.Fatalf("adopted symlinked file: %+v", parts)
	}
}

func TestCheckpointedRecoveryRefusesExistingTarget(t *testing.T) {
	_, pending, _ := createCheckpointedTS(t)
	finished := strings.TrimSuffix(pending, ".part")
	other := []byte("newer output")
	if err := os.WriteFile(finished, other, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverPersistedPart(pending); err == nil {
		t.Fatal("a checkpointed part overwrote existing media")
	}
	got, err := os.ReadFile(finished)
	if err != nil || !bytes.Equal(got, other) {
		t.Fatal("existing media was changed", err)
	}
}

func TestFindRecoveredPartsDoesNotSelectConflictingOutput(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "record")
	pending := TSPath(stem, 1)
	writeLegacyTS(t, pending)
	final := strings.TrimSuffix(pending, ".part")
	foreign := []byte("not the same recording")
	if err := os.WriteFile(final, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	parts := FindRecoveredParts(stem, []Part{{Path: pending, Duration: 3}})
	if len(parts) != 0 {
		t.Fatalf("ambiguous completed path was adopted: %+v", parts)
	}
	got, err := os.ReadFile(final)
	if err != nil || !bytes.Equal(got, foreign) {
		t.Fatal("foreign output was modified", err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Fatal("unpublished source was deleted", err)
	}
}
