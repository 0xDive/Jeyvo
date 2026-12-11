package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGPUSelectionAndNoSilentSoftwareFallback(t *testing.T) {
	caps := VideoCapabilities{FFmpegPresent: true, NVENCH264: true, NVENCHEVC: true}
	for _, c := range []struct{ mode, backend, expected string }{
		{"copy", "auto", "copy"},
		{"h264", "auto", "nvenc"},
		{"hevc", "nvenc", "nvenc"},
	} {
		gpu, err := chooseGPU(Settings{VideoMode: c.mode, GPUBackend: c.backend}, caps)
		if err != nil || gpu != c.expected {
			t.Fatalf("%v -> %q, %v", c, gpu, err)
		}
	}
	caps.FFmpegPresent = false
	_, err := chooseGPU(Settings{VideoMode: "hevc", GPUBackend: "auto"}, caps)
	if err == nil {
		t.Fatal("GPU processing must fail if FFmpeg is absent")
	}
	caps.FFmpegPresent = true
	caps.NVENCH264 = false
	_, err = chooseGPU(Settings{VideoMode: "h264", GPUBackend: "auto"}, caps)
	if err == nil {
		t.Fatal("GPU processing must fail when requested codec is not available")
	}
	if runtime.GOOS != "darwin" {
		_, err = chooseGPU(Settings{VideoMode: "hevc", GPUBackend: "videotoolbox"}, caps)
		if err == nil {
			t.Fatal("VideoToolbox must not be selected outside macOS")
		}
	}
}

func TestGPUFFmpegArguments(t *testing.T) {
	for _, test := range []struct{ backend, mode, must string }{
		{"nvenc", "h264", "h264_nvenc"},
		{"nvenc", "hevc", "hevc_nvenc"},
		{"videotoolbox", "h264", "h264_videotoolbox"},
		{"videotoolbox", "hevc", "hevc_videotoolbox"},
	} {
		settings := Settings{OutputContainer: "mp4", VideoMode: test.mode}
		args := ffmpegGPUArgs(settings, test.backend, "in.ts", "out.mp4")
		text := " " + strings.Join(args, " ") + " "
		if !strings.Contains(text, " "+test.must+" ") {
			t.Fatalf("missing %s in %v", test.must, args)
		}
		if !strings.Contains(text, " -c:a copy ") {
			t.Fatalf("audio must not be reencoded: %v", args)
		}
		if test.mode == "hevc" && !strings.Contains(text, " -tag:v hvc1 ") {
			t.Fatalf("missing hvc1 tag: %v", args)
		}
		if test.backend == "videotoolbox" && !strings.Contains(text, " -allow_sw 0 ") {
			t.Fatal("VideoToolbox software fallback must be disabled")
		}
	}
}

func TestGPUFailurePreservesTS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh script only for Unix test host")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "record.ts")
	target := filepath.Join(dir, "record.mp4")
	contents := []byte("original TS should never disappear")
	if err := os.WriteFile(src, contents, 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "ffmpeg")
	// Pretend encoder is installed, then simulate GPU driver failure.
	code := "#!/bin/sh\nif [ \"$2\" = '-encoders' ]; then printf ' V..... h264_nvenc NVIDIA\\n'; exit 0; fi\necho 'cannot load NVENC driver' >&2\nexit 1\n"
	if err := os.WriteFile(script, []byte(code), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEYVO_FFMPEG", script)
	settings := Settings{VideoMode: "h264", GPUBackend: "nvenc", OutputContainer: "mp4"}
	_, _, err := transcodeGPU(context.Background(), src, target, settings)
	if err == nil {
		t.Fatal("expected driver failure")
	}
	data, e := os.ReadFile(src)
	if e != nil || string(data) != string(contents) {
		t.Fatal("TS was not retained")
	}
	if _, e = os.Stat(target); !os.IsNotExist(e) {
		t.Fatal("a failed GPU encode must not claim output exists")
	}
}

func TestNewProcessingDefaults(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.read().Settings
	if cfg.VideoMode != "copy" || cfg.GPUBackend != "auto" {
		t.Fatalf("bad defaults: %+v", cfg)
	}
}
