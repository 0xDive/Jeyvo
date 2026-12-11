//go:build !windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The standalone media tool runs FFmpeg as a child. Cancelling only its PID
// leaves a CPU/GPU encoder alive, so the process group must be terminated.
func TestCancelledBackgroundProcessDoesNotLeaveChildRunning(t *testing.T) {
	dir := t.TempDir()
	heartbeat := filepath.Join(dir, "beats")
	ctx, cancel := context.WithCancel(context.Background())
	cmd := backgroundCommandContext(ctx, "sh", "-c", `while :; do printf 'beat\n' >> "$1"; sleep 0.07; done`, "--", heartbeat)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitFor) {
		data, _ := os.ReadFile(heartbeat)
		if strings.Count(string(data), "beat") >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("background process did not terminate promptly")
	}
	first, _ := os.ReadFile(heartbeat)
	time.Sleep(220 * time.Millisecond)
	second, _ := os.ReadFile(heartbeat)
	if len(second) > len(first) {
		t.Fatalf("child survived cancellation: %q", second[len(first):])
	}
}
