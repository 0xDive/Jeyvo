package capturestore

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func syntheticTS(packets int) []byte {
	data := make([]byte, packets*188)
	for i := 0; i < packets; i++ {
		data[i*188] = 0x47
		data[i*188+1] = byte(i + 1)
	}
	return data
}

func createCheckpointedTS(t *testing.T) (string, string, []byte) {
	t.Helper()
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := syntheticTS(4)
	if err := os.WriteFile(path, append(bytes.Clone(data), []byte("uncommitted HTTP tail")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Part{Path: path, Bytes: int64(len(data)), Duration: 3.5}, 1, 42, 0, nil, nil, data); err != nil {
		t.Fatal(err)
	}
	return stem, path, data
}

func TestResumeAndSealCommittedPrefix(t *testing.T) {
	stem, path, committed := createCheckpointedTS(t)
	cp, err := Load(path)
	if err != nil || cp.Version != 2 || cp.File != "part-0001.ts" || cp.Segments != 1 || cp.Sequence != 42 || cp.Duration != 3.5 {
		t.Fatalf("unexpected checkpoint: %+v / %v", cp, err)
	}
	serialized, err := os.ReadFile(CheckpointPath(path))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := json.Unmarshal(serialized, &values); err != nil || values["version"] != float64(2) || values["file"] != "part-0001.ts" || values["last_segment_sha256"] == nil {
		t.Fatalf("checkpoint JSON compatibility changed: %v %+v", err, values)
	}
	if strings.Contains(string(serialized), stem) || strings.Contains(string(serialized), "uncommitted") {
		t.Fatal("checkpoint revealed the filesystem path or uncommitted data")
	}

	f, resumed, loaded, err := Resume(stem, 1)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Bytes != int64(len(committed)) || resumed.Bytes != int64(len(committed)) || resumed.Duration != 3.5 {
		t.Fatalf("resumed checkpoint mismatch: %+v %+v", loaded, resumed)
	}
	if offset, err := f.Seek(0, 1); err != nil || offset != int64(len(committed)) {
		t.Fatalf("writer did not resume at committed cursor: %v %v", offset, err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, committed) {
		t.Fatalf("resume did not safely truncate only crash tail: %v", err)
	}
	sealed, err := Seal(stem, 1, resumed)
	if err != nil {
		t.Fatal(err)
	}
	if sealed.Path != strings.TrimSuffix(path, ".part") || sealed.Bytes != int64(len(committed)) {
		t.Fatalf("unexpected sealed part: %+v", sealed)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("pending path still exists: %v", err)
	}
	if cp, err := Load(sealed.Path); err != nil || cp.Version != 2 {
		t.Fatalf("sealed path must keep original checkpoint: %+v %v", cp, err)
	}
}

func TestDamagedCommittedPrefixCannotBeTruncatedOrPublished(t *testing.T) {
	stem, path, _ := createCheckpointedTS(t)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original[10] ^= 0x5e // preserves TS sync bytes; only SHA-256 can reject it
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if f, _, _, err := Resume(stem, 1); err == nil {
		_ = f.Close()
		t.Fatal("tampered checkpoint was resumed")
	}
	if _, err := Seal(stem, 1, Part{Path: path}); err == nil {
		t.Fatal("tampered checkpoint was sealed")
	}
	if _, err := PublishCommittedSource(stem, 1, path); err == nil {
		t.Fatal("tampered checkpoint became publicly visible")
	}
	stillPending, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(stillPending, original) {
		t.Fatal("unverified bytes were modified or removed")
	}
}

func TestLegacyCheckpointCannotBeSealedAsStrong(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := syntheticTS(3)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Part{Path: path, Bytes: int64(len(data)), Duration: 1}, 1, 1, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(stem, 1, Part{Path: path}); err == nil {
		t.Fatal("legacy V1 checkpoint unexpectedly sealed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("legacy source must remain for manual recovery: %v", err)
	}
}

func TestPendingCaptureRejectsAmbiguityAndSymlink(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ts"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(strings.TrimSuffix(path, ".ts.part")+".mp4.part", []byte("mp4"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := FindPending(stem, 1); err == nil {
		t.Fatal("ambiguous containers must never be chosen")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // symlinks may require a separately enabled Windows privilege
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(path), "part-0001.mp4.part"), path); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, err := FindPending(stem, 1); err == nil {
		t.Fatal("symlink pending source must not be opened")
	}
}

func TestCheckpointDirectorySymlinkIsRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions vary on Windows")
	}
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Dir(CheckpointPath(path))); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	data := syntheticTS(2)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Part{Path: path, Bytes: int64(len(data)), Duration: 1}, 1, 1, 0, nil, nil, data); err == nil {
		t.Fatal("checkpoint was written through a symlink")
	}
	if _, err := Load(path); err == nil {
		t.Fatal("checkpoint was loaded through a symlink")
	}
	items, err := os.ReadDir(outside)
	if err != nil || len(items) != 0 {
		t.Fatalf("outside directory was modified: %v %+v", err, items)
	}
}

func TestSourcePublishingIsIdempotentButNeverOverwrites(t *testing.T) {
	stem, path, _ := createCheckpointedTS(t)
	alias, err := PublishCommittedSource(stem, 1, path)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := PublishCommittedSource(stem, 1, path); err != nil || again != alias {
		t.Fatalf("idempotent publication failed: %s %v", again, err)
	}
	if !IsPublishedSource(stem, 1, path) {
		t.Fatal("published source is not a hard link to the original")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte("another recording's source"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishCommittedSource(stem, 1, path); err == nil {
		t.Fatal("source publication overwrote an unrelated existing file")
	}
	data, err := os.ReadFile(alias)
	if err != nil || string(data) != "another recording's source" {
		t.Fatal("unrelated file was changed")
	}
}

func mp4Box(kind string, payload []byte) []byte {
	box := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(box, uint32(len(box)))
	copy(box[4:8], kind)
	copy(box[8:], payload)
	return box
}

func TestFMP4ResumeAuthenticatesInitialization(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := filepath.Join(WorkDir(stem), "part-0001.mp4.part")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	init := append(mp4Box("ftyp", []byte("isom")), mp4Box("moov", []byte("fake"))...)
	fragment := append(mp4Box("moof", []byte("frame")), mp4Box("mdat", []byte("sample"))...)
	committed := append(bytes.Clone(init), fragment...)
	if err := os.WriteFile(path, append(bytes.Clone(committed), []byte("uncommitted")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Part{Path: path, Bytes: int64(len(committed)), Duration: 2}, 1, 4, 0, nil, nil, fragment); err != nil {
		t.Fatal(err)
	}
	cp, err := Load(path)
	if err != nil || cp.InitBytes != int64(len(init)) || cp.InitSHA256 == "" {
		t.Fatalf("fMP4 init boundary not authenticated: %+v %v", cp, err)
	}
	f, part, _, err := Resume(stem, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	sealed, err := Seal(stem, 1, part)
	if err != nil || sealed.Bytes != int64(len(committed)) {
		t.Fatalf("fMP4 seal failed: %+v %v", sealed, err)
	}
	data, err := os.ReadFile(sealed.Path)
	if err != nil || !bytes.Equal(data, committed) {
		t.Fatalf("fMP4 bytes altered during resume: %v", err)
	}
	// Restore the unfinished source and mutate its initialization, leaving
	// the last media fragment intact. The initialization hash must reject it.
	if err := os.Rename(sealed.Path, path); err != nil {
		t.Fatal(err)
	}
	data[10] ^= 0x1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if f, _, _, err := Resume(stem, 1); err == nil {
		_ = f.Close()
		t.Fatal("fMP4 with changed authenticated init was resumed")
	}
}

func TestAACClocksSurviveCheckpointReopen(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording.audio")
	path := filepath.Join(WorkDir(stem), "part-0001.aac.part")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x00, 0xe0, 0xfc}
	if err := os.WriteFile(path, frame, 0600); err != nil {
		t.Fatal(err)
	}
	firstClock := uint64(90000)
	if err := Save(path, Part{Bytes: int64(len(frame)), Duration: 1}, 1, 12, 0, nil, &firstClock, frame); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = out.Write(frame)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	secondClock := uint64(180000)
	if err := Save(path, Part{Bytes: 2 * int64(len(frame)), Duration: 2}, 2, 13, 0, nil, &secondClock, frame); err != nil {
		t.Fatal(err)
	}
	cp, err := Load(path)
	if err != nil || cp.PackedAudioFirstClock == nil || cp.PackedAudioLastClock == nil ||
		*cp.PackedAudioFirstClock != firstClock || *cp.PackedAudioLastClock != secondClock {
		t.Fatalf("AAC clocks were not preserved across checkpoint commits: %+v %v", cp, err)
	}
	f, part, _, err := Resume(stem, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := Seal(stem, 1, part); err != nil {
		t.Fatalf("checkpointed ADTS cannot be sealed: %v", err)
	}
}

func TestCleanupDoesNotFollowRecoveryDirectorySymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions vary on Windows")
	}
	stem := filepath.Join(t.TempDir(), "recording")
	if err := os.MkdirAll(WorkDir(stem), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.json")
	if err := os.WriteFile(keep, []byte(`{"unrelated":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(WorkDir(stem), ".recovery")
	if err := os.Symlink(outside, alias); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	CleanupCheckpoints(stem)
	if data, err := os.ReadFile(keep); err != nil || string(data) != `{"unrelated":true}` {
		t.Fatalf("cleanup followed a symlink and altered unrelated data: %q %v", data, err)
	}
}
