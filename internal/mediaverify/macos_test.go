package mediaverify

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacCompatibilityClassifiesWithoutPretendingToRunQuickTime(t *testing.T) {
	tests := []struct {
		name    string
		streams []macProbeStream
		status  string
	}{
		{"ordinary", []macProbeStream{{CodecType: "video", CodecName: "h264", Profile: "High", PixFmt: "yuv420p", CodecTag: "avc1"}, {CodecType: "audio", CodecName: "aac"}}, "parameters_ok"},
		{"unusual_sample_entry", []macProbeStream{{CodecType: "video", CodecName: "h264", Profile: "Main", PixFmt: "yuv420p", CodecTag: "mp4v"}}, "remux_suggested"},
		{"ten_bit", []macProbeStream{{CodecType: "video", CodecName: "h264", Profile: "High 10", PixFmt: "yuv420p10le", CodecTag: "avc1"}}, "recode_suggested"},
		{"four_two_two", []macProbeStream{{CodecType: "video", CodecName: "h264", Profile: "High 4:2:2", PixFmt: "yuv422p", CodecTag: "avc1"}}, "recode_suggested"},
		{"av1", []macProbeStream{{CodecType: "video", CodecName: "av1", PixFmt: "yuv420p", CodecTag: "av01"}}, "recode_suggested"},
		{"unusual_audio", []macProbeStream{{CodecType: "video", CodecName: "h264", Profile: "High", PixFmt: "yuv420p", CodecTag: "avc1"}, {CodecType: "audio", CodecName: "opus"}}, "recode_suggested"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := macAnalyzeStreams(tc.streams)
			if err != nil || result.Status != tc.status {
				t.Fatalf("result=%+v error=%v", result, err)
			}
			if !strings.Contains(result.Caveat, "VideoToolbox") {
				t.Fatal("QuickTime uncertainty disappeared")
			}
		})
	}
	if _, err := macAnalyzeStreams([]macProbeStream{{CodecType: "audio", CodecName: "aac"}}); err == nil {
		t.Fatal("audio-only was accepted")
	}
}

func TestMacCompatibilityRejectsInvalidMediaAndReadsRealFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake.mp4")
	if err := os.WriteFile(fake, []byte("not media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectMacCompatibility(context.Background(), fake); err == nil {
		t.Fatal("accepted invalid container")
	}
	sample := filepath.Join(dir, "good.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25:duration=1", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-movflags", "+faststart", "-y", sample)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, output)
	}
	report, err := InspectMacCompatibility(context.Background(), sample)
	if err != nil || report.Status != "parameters_ok" || report.VideoCodec != "h264" {
		t.Fatalf("report %+v error %v", report, err)
	}
}
