package mediaverify

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleCodecEnvelopeAcceptsAVCAndRejectsHigh10(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("needs ffprobe")
	}
	fixture := filepath.Join("testdata", "avc_aac.mp4")
	if _, err := os.Stat(fixture); err == nil {
		if err := VerifyAppleCodecEnvelope(context.Background(), fixture); err != nil {
			t.Fatalf("ordinary H264 AAC MP4 rejected: %v", err)
		}
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg")
	}
	folder := t.TempDir()
	target := filepath.Join(folder, "10bit.mp4")
	// FFmpeg builds vary: skip only when 10-bit x264 is unavailable.
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-threads", "1", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=20", "-t", "0.4", "-pix_fmt", "yuv420p10le", "-c:v", "libx264", "-threads:v", "1", "-y", target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("10-bit encoder unavailable: %v %s", err, out)
	}
	if err := VerifyAppleCodecEnvelope(context.Background(), target); err == nil || !strings.Contains(err.Error(), "yuv420p") {
		t.Fatalf("QuickTime unsafe 10-bit H264 accepted: %v", err)
	}
}
