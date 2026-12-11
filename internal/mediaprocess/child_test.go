package mediaprocess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The child harness deliberately uses the Go test executable rather than
// requiring an FFmpeg installation to verify process handling.
func TestMediaChildHelper(t *testing.T) {
	mode := os.Getenv("JEYVO_TEST_MEDIA_CHILD")
	if mode == "" {
		return
	}
	switch mode {
	case "success":
		fmt.Println(`{"event":"started","percent":0}`)
		fmt.Println(`not JSON`)
		fmt.Println(`{"event":"progress","variant":"720","percent":38,"bytes":1000}`)
		fmt.Println(`{"event":"finished","percent":100}`)
	case "error":
		fmt.Fprintln(os.Stderr, "unauthorized https://example.com/stream?token=PRIVATE_KEY")
		os.Exit(7)
	case "wait":
		time.Sleep(30 * time.Second)
	case "huge":
		fmt.Println(strings.Repeat("x", 256*1024))
		time.Sleep(30 * time.Second)
	}
}

func runTestMediaChild(ctx context.Context, report func(Event), redact func(string) string) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	return RunChild(ctx, binary, []string{"-test.run=^TestMediaChildHelper$"}, report, redact)
}

func TestRunChildReportsProgress(t *testing.T) {
	t.Setenv("JEYVO_TEST_MEDIA_CHILD", "success")
	var events []Event
	if err := runTestMediaChild(context.Background(), func(e Event) { events = append(events, e) }, nil); err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[1].Event != "progress" || events[1].Variant != "720" || events[1].Bytes != 1000 || events[2].Percent != 100 {
		t.Fatalf("bad events: %+v", events)
	}
}

func TestRunChildNeverLeaksRawStderr(t *testing.T) {
	t.Setenv("JEYVO_TEST_MEDIA_CHILD", "error")
	err := runTestMediaChild(context.Background(), nil, func(s string) string {
		return strings.ReplaceAll(s, "PRIVATE_KEY", "[redacted]")
	})
	if err == nil || !strings.Contains(err.Error(), "[redacted]") || strings.Contains(err.Error(), "PRIVATE_KEY") {
		t.Fatalf("diagnostic not sanitized: %v", err)
	}
	// Missing redactor must fail closed, not print unaudited child output.
	err = runTestMediaChild(context.Background(), nil, nil)
	if err == nil || strings.Contains(err.Error(), "PRIVATE_KEY") {
		t.Fatalf("raw stderr escaped without redactor: %v", err)
	}
}

func TestRunChildCancellation(t *testing.T) {
	t.Setenv("JEYVO_TEST_MEDIA_CHILD", "wait")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := runTestMediaChild(ctx, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 5*time.Second {
		t.Fatalf("child process not cancelled: %v", err)
	}
}

func TestStderrTailIsBounded(t *testing.T) {
	var tail stderrTail
	chunks := []string{strings.Repeat("A", 1000), strings.Repeat("B", 2500), "z"}
	for _, s := range chunks {
		if _, err := tail.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if len(tail.tail) != 2048 || tail.tail[len(tail.tail)-1] != 'z' || strings.Contains(tail.String(), "A") {
		t.Fatal("stderr tail not truncated correctly")
	}
}

func TestRunChildOversizedProgressKillsProcess(t *testing.T) {
	t.Setenv("JEYVO_TEST_MEDIA_CHILD", "huge")
	started := time.Now()
	err := runTestMediaChild(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "чтение прогресса") || time.Since(started) > 5*time.Second {
		t.Fatalf("oversized output stalled process: %v", err)
	}
}
