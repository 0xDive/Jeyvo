package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeIOStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var buf bytes.Buffer
	writer := contextWriter{ctx, &buf}
	reader := contextReader{ctx, bytes.NewBufferString("video")}
	if _, err := writer.Write([]byte("before")); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := writer.Write([]byte("after")); !errors.Is(err, context.Canceled) {
		t.Fatalf("write after cancel: %v", err)
	}
	if _, err := reader.Read(make([]byte, 5)); !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancel: %v", err)
	}
	if buf.String() != "before" {
		t.Fatal("wrote after cancellation")
	}
}
func TestCancelledNativeRemuxDoesNotCreateFinalOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "part.ts")
	target := filepath.Join(dir, "output.mp4")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RemuxTSInputsContext(ctx, []string{source}, target, "mp4"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := JoinFragmentedMP4Context(ctx, []string{source}, target); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("unexpected output", err)
	}
	if content, _ := os.ReadFile(source); string(content) != "original" {
		t.Fatal("original modified")
	}
}
