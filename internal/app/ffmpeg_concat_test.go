package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

func TestJoinEncoderPriority(t *testing.T) {
	badInput := errors.New("bad source")
	for _, tc := range []struct {
		name            string
		noGPU, cancel   bool
		gpuErr, wantErr error
		want            string
	}{
		{name: "gpu", want: "h264_nvenc"},
		{name: "unavailable", noGPU: true, want: "libx264"},
		{name: "driver failure", gpuErr: mediaprocess.ErrJoinEncoder, want: "h264_nvenc,libx264"},
		{name: "cancel", cancel: true, gpuErr: mediaprocess.ErrJoinEncoder, wantErr: context.Canceled, want: "h264_nvenc"},
		{name: "source failure", gpuErr: badInput, wantErr: badInput, want: "h264_nvenc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			settings := Settings{VideoMode: VideoCopy, GPUBackend: "auto", HardwareDecode: true, EncodeProfile: "quality"}
			caps := VideoCapabilities{FFmpegPresent: true, NVENCH264: !tc.noGPU}
			var attempts []string
			size, err := tryJoinEncoders(ctx, settings, caps, func(string) {}, func(ctx context.Context, encoder string) (int64, error) {
				attempts = append(attempts, encoder)
				opts := ffmpeg.EncodingOptions(ctx)
				if opts.Profile != "quality" || opts.HardwareDecode != (encoder != "libx264") {
					t.Fatalf("options for %s: %+v", encoder, opts)
				}
				if tc.cancel {
					cancel()
				}
				if encoder != "libx264" && tc.gpuErr != nil {
					return 0, tc.gpuErr
				}
				return 123, nil
			})
			if !errors.Is(err, tc.wantErr) || strings.Join(attempts, ",") != tc.want || err == nil && size != 123 {
				t.Fatalf("attempts %v size %d err %v", attempts, size, err)
			}
		})
	}
}

func TestMixedH264ProfilesReencodedIntoSingleMP4(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires FFmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("requires FFprobe")
	}
	encoderList, err := exec.Command(ffmpeg, "-hide_banner", "-encoders").CombinedOutput()
	if err != nil || !strings.Contains(string(encoderList), "libx264") {
		t.Skip("requires libx264 for synthetic H264 test files")
	}
	dir := t.TempDir()
	fixtures := map[string]string{}
	for _, profile := range []string{"main", "high"} {
		target := filepath.Join(dir, profile+".mp4")
		args := []string{
			"-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "2", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
			"-t", "0.6", "-c:v", "libx264", "-threads:v", "2", "-profile:v", profile,
			"-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", target,
		}
		if b, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("create %s profile fixture: %v: %s", profile, err, b)
		}
		fixtures[profile] = target
	}
	// Same profile transitions as the user's actual seven-part Twitch video.
	var parts []string
	for i, profile := range []string{"main", "main", "high", "main", "main", "high", "high"} {
		p := filepath.Join(dir, "part0"+string(rune('1'+i))+".mp4")
		b, err := os.ReadFile(fixtures[profile])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, p)
	}
	target := filepath.Join(dir, "joined.mp4")
	if _, err := mergeLegacyMP4(context.Background(), parts, target); err == nil {
		t.Fatal("unsafe byte-copy merge should reject mixed H264 profile")
	}
	size, err := mediaprocess.MergePartsWithFFmpeg(context.Background(), parts, target, "libx264")
	if err != nil || size <= 10000 {
		t.Fatalf("merge failed: %v, size %d", err, size)
	}
	if _, err := os.Stat(parts[2]); err != nil {
		t.Fatalf("source part 3 was deleted: %v", err)
	}
	// A fully decoded stream tests more than merely recognizing mp4 headers.
	out, err := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-xerror", "-i", target, "-f", "null", "-").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("output cannot be decoded end-to-end: %v: %s", err, out)
	}
	// Check that all seven parts were retained, not just a decodable first part.
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", target).Output()
	if err != nil {
		t.Fatalf("could not probe total duration: %v", err)
	}
	duration, err := strconv.ParseFloat(strings.TrimSpace(string(probe)), 64)
	if err != nil || duration < 4.0 || duration > 5.0 {
		t.Fatalf("7 x 0.6-second parts should be about 4.2 seconds, got %f: %v", duration, err)
	}
	streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", target).Output()
	if err != nil || !strings.Contains(string(streams), "video") || !strings.Contains(string(streams), "audio") {
		t.Fatalf("output lost audio or video: %v: %s", err, streams)
	}
	if _, err := mediaprocess.MergePartsWithFFmpeg(context.Background(), parts, target, "libx264"); err == nil {
		t.Fatal("overwrote existing merged recording")
	}
	if _, err := mediaprocess.MergePartsWithFFmpeg(context.Background(), parts, filepath.Join(dir, "wrong.mp4"), "who-knows"); err == nil {
		t.Fatal("accepted unknown encoder")
	}
}
