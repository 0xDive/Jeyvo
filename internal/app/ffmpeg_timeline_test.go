package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
)

// Real event log, 2026-10-24: a 28,850-second HLS recording yielded
// out_time_us=126629630667 (~35 hours). Never let this copy run for 15 minutes
// and consume 28 GB merely because FFmpeg ultimately exits with status 0.
func TestTimelineGuardAgainstRealCaptureLog(t *testing.T) {
	ctx := withFFmpegTimelineGuard(context.Background(), 28850.2)
	for _, us := range []string{"74730667", "21431653667", "28850200000"} {
		if err := ffmpegTimelineViolation(ctx, map[string]string{"out_time_us": us}); err != nil {
			t.Fatalf("valid progress %s failed: %v", us, err)
		}
	}
	for _, us := range []string{"34866112000", "126629630667"} {
		if err := ffmpegTimelineViolation(ctx, map[string]string{"out_time_us": us}); !errors.Is(err, errFFmpegTimelineExceeded) {
			t.Fatalf("bad timestamp %s was not rejected: %v", us, err)
		}
	}
	if err := ffmpegTimelineViolation(context.Background(), map[string]string{"out_time_us": "126629630667"}); err != nil {
		t.Fatalf("unrelated FFmpeg jobs must be unaffected: %v", err)
	}
	if err := ffmpegTimelineViolation(withFFmpegTimelineGuard(context.Background(), 10), map[string]string{"out_time_us": "not-a-number"}); err != nil {
		t.Fatalf("missing progress is not evidence of corrupt source: %v", err)
	}
}

// This helper simulates a muxer reporting impossible progress while still
// running. The parent must terminate only the offending subprocess.
func TestFFmpegProgressHelperProcess(t *testing.T) {
	if os.Getenv("JEYVO_FFMPEG_TEST_HELPER") == "" {
		return
	}
	fmt.Fprint(os.Stdout, "frame=100\nout_time_us=36000000000\nprogress=continue\n")
	if os.Getenv("JEYVO_FFMPEG_TEST_HELPER") == "packet" {
		fmt.Fprintln(os.Stderr, "[mpegts] Packet corrupt (stream = 1, dts = 268558470)")
	}
	if os.Getenv("JEYVO_FFMPEG_TEST_HELPER") == "warning" {
		fmt.Fprint(os.Stderr, "[mp4] pts has no value\n")
	}
	if os.Getenv("JEYVO_FFMPEG_TEST_HELPER") == "bad" {
		time.Sleep(20 * time.Second)
	}
}

func TestFFmpegTimelineStopsRunawayProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ctx = withFFmpegTimelineGuard(ctx, 28850.2)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFmpegProgressHelperProcess$")
	cmd.Env = append(os.Environ(), "JEYVO_FFMPEG_TEST_HELPER=bad")
	start := time.Now()
	_, err := runFFmpeg(ctx, cmd)
	if !errors.Is(err, errFFmpegTimelineExceeded) {
		t.Fatalf("FFmpeg did not terminate on impossible out_time: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("runaway muxer was not stopped promptly")
	}
}

func TestTimelineGuardDoesNotStopValidJobs(t *testing.T) {
	ctx := withFFmpegTimelineGuard(context.Background(), 36000)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFmpegProgressHelperProcess$")
	cmd.Env = append(os.Environ(), "JEYVO_FFMPEG_TEST_HELPER=good")
	if _, err := runFFmpeg(ctx, cmd); err != nil {
		t.Fatalf("unexpected FFmpeg guard interruption: %v", err)
	}
}

func TestWarningWithExitZeroIsFailedForGuardedCopy(t *testing.T) {
	ctx := withFFmpegTimelineGuard(context.Background(), 36000)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFmpegProgressHelperProcess$")
	cmd.Env = append(os.Environ(), "JEYVO_FFMPEG_TEST_HELPER=warning")
	_, err := runFFmpeg(ctx, cmd)
	if !errors.Is(err, errFFmpegTimelineExceeded) {
		t.Fatalf("exit code 0 with broken MP4 timeline must not count as success: %v", err)
	}
}

func TestCorruptPacketIsNotTimelineOverrun(t *testing.T) {
	ctx := withFFmpegTimelineGuard(context.Background(), 36000)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFmpegProgressHelperProcess$")
	cmd.Env = append(os.Environ(), "JEYVO_FFMPEG_TEST_HELPER=packet")
	_, err := runFFmpeg(ctx, cmd)
	if !errors.Is(err, ffmpeg.ErrCorruptPacket) || errors.Is(err, errFFmpegTimelineExceeded) {
		t.Fatalf("incorrect copy warning: %v", err)
	}
}
