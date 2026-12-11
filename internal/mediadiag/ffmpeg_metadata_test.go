package mediadiag

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFFmpegModeDistinguishesHardwareFromCopyAndCPU(t *testing.T) {
	cases := []struct {
		args                 []string
		mode, backend, codec string
	}{
		{[]string{"-f", "concat", "-i", "playlist.txt", "-c", "copy", "-f", "mp4", "out.mp4"}, "copy", "none", "copy"},
		{[]string{"-i", "source.ts", "-c:v", "h264_nvenc", "-hwaccel", "cuda", "-preset", "p5", "-c:a", "copy", "-f", "mp4", "output.mp4"}, "gpu", "nvenc", "h264_nvenc"},
		{[]string{"-i", "source.mp4", "-c:v", "hevc_videotoolbox", "-allow_sw", "0", "-f", "mp4", "output.mp4"}, "gpu", "videotoolbox", "hevc_videotoolbox"},
		{[]string{"-i", "source.mp4", "-c:v", "libx264", "-crf", "18", "-f", "mp4", "out.mp4"}, "cpu", "software", "libx264"},
		{[]string{"-i", "file.mp4", "-f", "null", "-"}, "decode", "unknown", ""},
	}
	for _, tt := range cases {
		got := DescribeFFmpegArgs("ffmpeg", tt.args)
		if got["mode"] != tt.mode || got["backend"] != tt.backend || got["video_encoder"] != tt.codec {
			t.Fatalf("%v: %+v", tt.args, got)
		}
		if tt.mode == "copy" && strings.Contains(processingLabel(got), "CPU") {
			t.Fatal("copy misreported as CPU render")
		}
	}
}

func TestFFmpegMetadataDoesNotStorePathsAndURLs(t *testing.T) {
	secret := "https://cdn.example/a.m3u8?token=SECRET012345"
	args := []string{"-i", secret, "-filter_complex", "drawtext=text=PERSONALDATA:file=/home/secret", "-map", "0:v:0", "-c:v", "h264_nvenc", "-preset", "p5", "-f", "mp4", "/home/person/movies/PRIVATE.mp4"}
	events := []Event{}
	ctx := WithSink(context.Background(), func(ev Event) { events = append(events, ev) })
	started := Start(ctx, "/usr/local/bin/ffmpeg", args)
	Emit(ctx, FFmpegProgress("/usr/local/bin/ffmpeg", args, map[string]string{
		"fps": "89.3", "frame": "100", "out_time": "00:00:05.0", "progress": "continue", "speed": "2.4x", "total_size": "8192", "random": "access_token=SECRET456",
	}, 4*time.Second, 107))
	Finish(ctx, "ffmpeg", started, "", false, nil)
	if len(events) != 3 {
		t.Fatalf("events %+v", events)
	}
	if events[0].Details["backend"] != "nvenc" || events[1].Details["fps"] != "89.3" || events[1].Details["pid"] != "107" {
		t.Fatalf("missing start/progress metadata %+v", events)
	}
	for _, ev := range events {
		for _, secret := range []string{"SECRET", "PERSONALDATA", "PRIVATE.mp4", "a.m3u8", "/home/secret"} {
			if strings.Contains(ev.Message, secret) {
				t.Fatalf("message leaked %q: %+v", secret, ev)
			}
			for k, v := range ev.Details {
				if strings.Contains(v, secret) {
					t.Fatalf("detail %s leaked %q: %+v", k, secret, ev)
				}
			}
		}
	}
}

func TestFFmpegProgressDoesNotTrustUnvalidatedFields(t *testing.T) {
	ev := FFmpegProgress("ffmpeg", []string{"-i", "file.mp4", "-c:v", "libx265"}, map[string]string{
		"fps": "89xERR", "frame": "0 & rm *", "speed": "https://bad.test?token=SECRETTOKEN", "bitrate": "123.2kbits/s", "out_time": "00:01:20.123", "progress": "end",
	}, 2*time.Second, 301)
	if ev.Details["fps"] != "" || ev.Details["frames"] != "" || ev.Details["speed"] != "" {
		t.Fatal(ev.Details)
	}
	if ev.Details["bitrate"] != "123.2kbits/s" || ev.Details["media_time"] != "00:01:20.123" || ev.Details["progress_state"] != "end" {
		t.Fatal(ev.Details)
	}
	if strings.Contains(ev.Message, "SECRETTOKEN") {
		t.Fatal(ev.Message)
	}
}
