package capturestore

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestAppendSegmentCommitsBeforePublishingMetadata(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	first, second := syntheticTS(2), syntheticTS(3)
	part, offset, unsafe, err := AppendSegment(f, path, Part{Path: path}, first, SegmentCommit{Segments: 1, Sequence: 10, Duration: 2})
	if err != nil || unsafe || offset != 0 || part.Bytes != int64(len(first)) || part.Duration != 2 {
		t.Fatalf("first commit: %+v offset=%d unsafe=%v err=%v", part, offset, unsafe, err)
	}
	part, offset, unsafe, err = AppendSegment(f, path, part, second, SegmentCommit{Segments: 2, Sequence: 11, Duration: 3})
	if err != nil || unsafe || offset != int64(len(first)) || part.Bytes != int64(len(first)+len(second)) || part.Duration != 5 {
		t.Fatalf("second commit: %+v offset=%d unsafe=%v err=%v", part, offset, unsafe, err)
	}
	cp, err := Load(path)
	if err != nil || cp.Version != 2 || cp.Segments != 2 || cp.Sequence != 11 || cp.Bytes != part.Bytes || cp.Duration != part.Duration {
		t.Fatalf("checkpoint did not advance with durable segment: %+v %v", cp, err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, append(bytes.Clone(first), second...)) {
		t.Fatalf("committed media differs from appended segments: %v", err)
	}
}

func TestAppendSegmentRollsBackWhenCheckpointRejectsCommit(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	media := syntheticTS(2)
	previous, _, unsafe, err := AppendSegment(f, path, Part{Path: path}, media, SegmentCommit{Segments: 1, Sequence: 100, Duration: 1})
	if err != nil || unsafe {
		t.Fatalf("initial commit failed: %v", err)
	}
	invalidClock := uint64(90000) // packed AAC metadata cannot be stored in TS
	result, offset, unsafe, err := AppendSegment(f, path, previous, syntheticTS(3), SegmentCommit{
		Segments: 2, Sequence: 101, Duration: 1, PackedAudioClock: &invalidClock,
	})
	if err == nil || unsafe || offset != previous.Bytes || result != previous {
		t.Fatalf("bad checkpoint did not roll back safely: %+v off=%d unsafe=%v err=%v", result, offset, unsafe, err)
	}
	cp, err := Load(path)
	if err != nil || cp.Sequence != 100 || cp.Bytes != previous.Bytes {
		t.Fatalf("failed commit advanced checkpoint: %+v %v", cp, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, media) {
		t.Fatalf("failed commit altered confirmed prefix: %v", err)
	}
}

func TestAppendSegmentFlagsUnsafeFileWhenRollbackFails(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, syntheticTS(2), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path) // a simulated writer whose permissions were lost
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _, unsafe, err := AppendSegment(f, path, Part{Path: path}, syntheticTS(2), SegmentCommit{Segments: 1, Sequence: 1})
	if err == nil || !unsafe {
		t.Fatalf("failed rollback must mark file unsafe: %v unsafe=%v", err, unsafe)
	}
}

func TestAppendSegmentRejectsWriterPathMismatch(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := TSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, syntheticTS(2), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(path), "unrelated.ts.part")
	f, err := os.OpenFile(other, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, _, unsafe, err := AppendSegment(f, path, Part{Path: path}, syntheticTS(2), SegmentCommit{Segments: 1}); err == nil || unsafe {
		t.Fatalf("commit to a different inode was not rejected safely: %v unsafe=%v", err, unsafe)
	}
	if st, err := os.Stat(other); err != nil || st.Size() != 0 {
		t.Fatalf("mismatched writer was unexpectedly mutated: %+v %v", st, err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("checkpoint was committed for the wrong inode")
	}
}
