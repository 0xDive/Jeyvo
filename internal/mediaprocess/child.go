package mediaprocess

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/0xDive/jeyvo/internal/platform"
)

// RunChild executes the Jeyvo media subcommand without starting the recording
// server. It streams structured progress and bounds diagnostic stderr while
// using the platform's process-tree cancellation (including FFmpeg children).
// The caller validates input/output paths and supplies a diagnostic redactor.
func RunChild(ctx context.Context, binary string, args []string, report func(Event), redact func(string) string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := platform.CommandContext(ctx, binary, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr stderrTail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}

	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 1024), 128*1024)
	for scan.Scan() {
		var event Event
		if json.Unmarshal(scan.Bytes(), &event) != nil {
			continue
		}
		switch event.Event {
		case "progress", "started", "completed", "finished", "skipped":
			if report != nil {
				report(event)
			}
		}
	}
	scanErr := scan.Err()
	if scanErr != nil {
		// Scanner stopped reading. Terminate the process tree before Wait:
		// otherwise a verbose FFmpeg may block forever writing into the pipe.
		_ = platform.TerminateCommandTree(cmd)
	}
	waitErr := cmd.Wait() // always reap the child, including scanner failures
	if err := ctx.Err(); err != nil {
		return err
	}
	if scanErr != nil {
		return fmt.Errorf("чтение прогресса обработчика: %w", scanErr)
	}
	if waitErr != nil {
		// Never include raw subprocess output in errors. FFmpeg may print
		// authenticated HLS URLs, paths and credentials to stderr.
		if redact != nil {
			if message := strings.TrimSpace(redact(stderr.String())); message != "" {
				return fmt.Errorf("Jeyvo media: %w: %s", waitErr, message)
			}
		}
		return fmt.Errorf("Jeyvo media: %w", waitErr)
	}
	return nil
}

// stderrTail stores only the last 2 KiB, regardless of subprocess output size.
type stderrTail struct{ tail []byte }

func (b *stderrTail) Write(p []byte) (int, error) {
	const max = 2048
	n := len(p)
	if n >= max {
		b.tail = append(b.tail[:0], p[n-max:]...)
		return n, nil
	}
	if len(b.tail)+n > max {
		b.tail = append(b.tail[:0], b.tail[len(b.tail)+n-max:]...)
	}
	b.tail = append(b.tail, p...)
	return n, nil
}

func (b *stderrTail) String() string { return strings.TrimSpace(string(b.tail)) }
