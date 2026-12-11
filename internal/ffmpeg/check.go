package ffmpeg

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/platform"
)

// Check verifies both helpers are actually runnable and reports their source.
// A file with a correct name but the wrong architecture must not pass.
func Check(ctx context.Context, out io.Writer) error {
	for _, item := range []struct {
		name     string
		override string
		find     func() (string, error)
	}{
		{"ffmpeg", "JEYVO_FFMPEG", Find},
		{"ffprobe", "JEYVO_FFPROBE", FindProbe},
	} {
		path, err := item.find()
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrToolsMissing, item.name, err)
		}
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		output, err := platform.CommandContext(limited, path, "-version").CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("%w: %s не запускается: %v", ErrToolsMissing, item.name, err)
		}
		line, _, _ := strings.Cut(string(output), "\n")
		if !strings.HasPrefix(strings.ToLower(line), item.name+" version ") {
			return fmt.Errorf("%w: %s вернул некорректную версию", ErrToolsMissing, item.name)
		}
		if _, err := fmt.Fprintf(out, "%s (%s): %s\n  %s\n", item.name, Source(path, item.override), line, path); err != nil {
			return err
		}
	}
	return nil
}
