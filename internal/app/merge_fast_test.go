package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func TestEncoderProfilesAndEstimatedRemaining(t *testing.T) {
	for _, test := range []struct{ profile, preset string }{
		{"fast", "p2"}, {"balanced", "p4"}, {"quality", "p6"},
	} {
		args, err := encoderQualityArgs("h264_nvenc", test.profile)
		if err != nil || !strings.Contains(strings.Join(args, " "), "-preset "+test.preset) {
			t.Fatalf("NVENC profile %s: %v / %v", test.profile, args, err)
		}
	}
	if _, err := encoderQualityArgs("h264_nvenc", "unknown"); err == nil {
		t.Fatal("accepted unknown profile")
	}
	p := parseFFmpegProgress(map[string]string{"out_time_us": "60000000", "speed": "2x"}, 360)
	if p.DurationSeconds != 360 || p.ETASeconds != 150 || p.Percent < 16 || p.Percent > 17 {
		t.Fatalf("incorrect ETA %v", p)
	}
	noETA := parseFFmpegProgress(map[string]string{"out_time_us": "60000000", "speed": "N/A"}, 360)
	if noETA.ETASeconds != 0 {
		t.Fatalf("fabricated ETA %v", noETA)
	}
}

func TestVerifiedCopyRejectsChangedSPSPPS(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires FFmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("requires FFprobe")
	}
	dir := t.TempDir()
	files := []string{}
	for _, profile := range []string{"main", "high"} {
		dest := filepath.Join(dir, profile+".mp4")
		cmd := exec.Command(ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "2", "-f", "lavfi", "-i", "testsrc2=size=176x100:rate=25", "-t", "0.6", "-c:v", "libx264", "-threads:v", "2", "-profile:v", profile, "-pix_fmt", "yuv420p", "-y", dest)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("libx264 fixture unavailable: %v: %s", err, out)
		}
		files = append(files, dest)
	}
	clone := filepath.Join(dir, "same.mp4")
	blob, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clone, blob, 0600); err != nil {
		t.Fatal(err)
	}
	if err := mediaverify.CheckCopyCompatibility(context.Background(), ffmpeg, []string{files[0], clone}); err != nil {
		t.Fatalf("identical compressed streams must be copy-compatible: %v", err)
	}
	if err := mediaverify.CheckCopyCompatibility(context.Background(), ffmpeg, files); err == nil || !strings.Contains(err.Error(), "SPS/PPS") {
		t.Fatalf("copy preflight accepted incompatible profiles: %v", err)
	}
	output := filepath.Join(dir, "unsafe.mp4")
	if _, err := remuxWithFFmpegCopy(context.Background(), files, output, "mp4"); err == nil {
		t.Fatal("unsafe FFmpeg copy did not reject incompatible H.264 profiles")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("unsafe final output exists: %v", err)
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatalf("lost source: %v", err)
	}
}
