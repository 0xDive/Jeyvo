package mediaprocess

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQualitySettingsAreConstrained(t *testing.T) {
	o := Options{Input: "video.mp4", OutputDir: "out", Qualities: []string{"source", "720"}, Encoder: "libx265", CRF: 27, Threads: 2}
	if err := Validate(o); err != nil {
		t.Fatal(err)
	}
	cases := []func(*Options){func(o *Options) { o.Encoder = "libx264" }, func(o *Options) { o.Qualities = []string{"../secret"} }, func(o *Options) { o.Qualities = []string{"source", "source"} }, func(o *Options) { o.CRF = 80 }, func(o *Options) { o.Threads = 500 }}
	for _, change := range cases {
		current := o
		current.Qualities = append([]string(nil), o.Qualities...)
		change(&current)
		if Validate(current) == nil {
			t.Errorf("accepted unsafe settings: %#v", current)
		}
	}
	args := strings.Join(ffmpegArgs(o, "720", "input.mp4", "out.mp4"), " ")
	for _, v := range []string{"-nostdin", "-n", "libx265", "min(ih\\,720)", "hvc1", "-threads 2", "-c:a aac"} {
		if !strings.Contains(args, v) {
			t.Errorf("missing ffmpeg setting %q in %s", v, args)
		}
	}
}
func TestMediaEncodingResumeIntegrityAndPreservesOriginal(t *testing.T) {
	if testing.Short() {
		t.Skip("requires real FFmpeg")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe unavailable")
	}
	root := t.TempDir()
	source := filepath.Join(root, "source.mp4")
	output := filepath.Join(root, "variants")
	build := exec.Command("ffmpeg", "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x480:rate=10:duration=1.3", "-f", "lavfi", "-i", "sine=frequency=500:duration=1.3", "-c:v", "mpeg4", "-q:v", "7", "-c:a", "aac", "-shortest", "-y", source)
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("create sample: %v %s", err, b)
	}
	origin, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	opts := Options{Input: source, OutputDir: output, Qualities: []string{"source", "720", "480", "360"}, Encoder: "libx265", CRF: 29, Threads: 1}
	events := []Event{}
	collect := func(e Event) { events = append(events, e) }
	if err := Run(ctx, opts, collect); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(output, "source.mp4")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"720.mp4"} {
		if _, err := os.Stat(filepath.Join(output, name)); !os.IsNotExist(err) {
			t.Fatalf("upscaled output created: %s: %v", name, err)
		}
	}
	manifest, err := ReadManifest(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Variants) != 3 || manifest.Variants["source"].Width != 640 {
		t.Fatalf("bad variants: %#v", manifest.Variants)
	}
	got, err := os.ReadFile(source)
	if err != nil || string(got) != string(origin) {
		t.Fatal("input was modified")
	}
	previous, err := os.Stat(filepath.Join(output, "source.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, opts, collect); err != nil {
		t.Fatal("resume: ", err)
	}
	next, err := os.Stat(filepath.Join(output, "source.mp4"))
	if err != nil || !previous.ModTime().Equal(next.ModTime()) {
		t.Fatalf("already completed rendition was transcoded again: %v", err)
	}
	foundSkip := false
	for _, e := range events {
		if e.Event == "skipped" && e.Variant == "720" {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatal("upscaling was not reported")
	}
	changed := opts
	changed.CRF = 28
	if err := Run(ctx, changed, nil); err == nil {
		t.Fatal("overwrote existing outputs with incompatible settings")
	}
	if err := os.WriteFile(filepath.Join(output, "source.mp4"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, opts, nil); err == nil {
		t.Fatal("corrupted output accepted as completed")
	}
	if got, _ := os.ReadFile(source); string(got) != string(origin) {
		t.Fatal("original not preserved on failure")
	}
}
func TestCancelledProcessingLeavesSource(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "movie.mp4")
	if err := os.WriteFile(in, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Run(ctx, Options{Input: in, OutputDir: filepath.Join(dir, "variants"), Qualities: []string{"source"}, Encoder: "libx265", CRF: 27, Threads: 1}, nil)
	if err == nil {
		t.Fatal("cancelled processing unexpectedly succeeded")
	}
	raw, _ := os.ReadFile(in)
	if string(raw) != "original" {
		t.Fatal("source modified")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("cancel not retained")
	}
}
