package capturestore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrepareVerifiedTSPrefixIsNonDestructiveAndIdempotent(t *testing.T) {
	_, source, confirmed := createCheckpointedTS(t)
	cp, err := Load(source)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := os.ReadFile(CheckpointPath(source))
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(t.TempDir(), "source-001.ts")
	var steps []int64
	callback := func(n int64) { steps = append(steps, n) }
	if err := PrepareVerifiedTS(context.Background(), source, stage, cp, callback); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(stage)
	if err != nil || !bytes.Equal(got, confirmed) {
		t.Fatalf("staged bytes not verified prefix: %v", err)
	}
	if err := PrepareVerifiedTS(context.Background(), source, stage, cp, callback); err != nil {
		t.Fatalf("retry rejected same published bytes: %v", err)
	}
	if len(steps) == 0 || steps[len(steps)-1] != int64(len(confirmed)) {
		t.Fatalf("progress not delivered for verified retry: %+v", steps)
	}
	raw, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(raw, original) {
		t.Fatal("recovery modified original input", err)
	}
	saved, err := os.ReadFile(CheckpointPath(source))
	if err != nil || !bytes.Equal(saved, checkpoint) {
		t.Fatal("recovery modified checkpoint", err)
	}
}

func TestPrepareVerifiedTSRefusesConflictingDestination(t *testing.T) {
	_, source, committed := createCheckpointedTS(t)
	cp, err := Load(source)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "source-001.ts")
	foreign := bytes.Repeat([]byte{0x47}, len(committed))
	foreign[100] = 0xff
	if err := os.WriteFile(dest, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareVerifiedTS(context.Background(), source, dest, cp, nil); err == nil {
		t.Fatal("recovery reused an unrelated destination")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, foreign) {
		t.Fatal("foreign file overwritten", err)
	}
}

func TestPrepareVerifiedTSRefusesCorruptionCancellationAndSymlinks(t *testing.T) {
	_, source, committed := createCheckpointedTS(t)
	cp, err := Load(source)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "source-001.ts")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := PrepareVerifiedTS(canceled, source, target, cp, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation succeeded: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("published output after cancellation", err)
	}

	f, err := os.OpenFile(source, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte{0x99}, int64(len(committed)-1)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := PrepareVerifiedTS(context.Background(), source, target, cp, nil); err == nil {
		t.Fatal("tampered checkpoint prefix accepted")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("published corrupted source", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(t.TempDir(), "foreign.ts.part")
	if err := os.WriteFile(foreign, committed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, source); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := PrepareVerifiedTS(context.Background(), source, target, cp, nil); err == nil {
		t.Fatal("symlinked source accepted")
	}
}

func TestPrepareProgressReaderMonotonicAcrossChunks(t *testing.T) {
	const length = 3*1024*1024 + 217
	input := bytes.NewReader(bytes.Repeat([]byte{0x47}, length))
	previous, steps := int64(0), 0
	reader := &progressReader{ctx: context.Background(), src: input, onProgress: func(done int64) {
		if done <= previous || done > length {
			t.Errorf("non-monotonic progress %d -> %d", previous, done)
		}
		previous, steps = done, steps+1
	}}
	count, err := io.Copy(io.Discard, reader)
	if err != nil || count != length || previous != length || steps < 3 {
		t.Fatalf("progress: count=%d err=%v last=%d steps=%d", count, err, previous, steps)
	}
}
