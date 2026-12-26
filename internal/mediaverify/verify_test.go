package mediaverify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeRejectsTruncatedAndEmptyMP4(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "broken.mp4")
	if err := os.WriteFile(file, []byte("\x00\x00\x00\x0cftypisom"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), file, 0); err == nil {
		t.Fatal("truncated file was accepted")
	}
}

func TestProbeReportsVideoAndAudio(t *testing.T) {
	file := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	if _, err := os.Stat(file); err != nil {
		t.Skip("fixture missing")
	}
	result, err := Verify(context.Background(), file, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.VideoCodec == "" || result.DurationSeconds <= 0 {
		t.Fatalf("missing stream data: %+v", result)
	}
	if result.Status != "verified" && result.Status != "basic" {
		t.Fatalf("unknown state: %+v", result)
	}
}

func TestMissingExpectedDurationRejected(t *testing.T) {
	file := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	if _, err := os.Stat(file); err != nil {
		t.Skip("fixture missing")
	}
	_, err := Verify(context.Background(), file, 7200)
	if err == nil || !strings.Contains(err.Error(), "длитель") {
		t.Fatalf("expected duration error, got %v", err)
	}
}

func TestNoFFprobeStillChecksContainer(t *testing.T) {
	file := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	if _, err := os.Stat(file); err != nil {
		t.Skip("fixture missing")
	}
	t.Setenv("JEYVO_FFPROBE", "/nonexistent/ffprobe")
	result, err := Verify(context.Background(), file, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "basic" {
		t.Fatalf("expected native check status, got %+v", result)
	}
}

func TestOverlongRemuxedMP4CannotPassAsVerified(t *testing.T) {
	// The reported session contains ~4h41m of HLS segments, while the MP4
	// exposes 9h of duration and playback freezes halfway through.
	if err := verifyDurationTolerance(9*3600, 4*3600+41*60+8); err == nil || !strings.Contains(err.Error(), "больше ожидаемой") {
		t.Fatalf("accepted nine-hour timestamp corruption: %v", err)
	}
	if err := verifyDurationTolerance(4*3600+41*60+8, 4*3600+41*60+8); err != nil {
		t.Fatalf("rejected proper duration: %v", err)
	}
	if err := verifyDurationTolerance(2.1, 1.05); err != nil {
		t.Fatalf("small fixture should tolerate rounded EXTINF seconds: %v", err)
	}
}

func TestLongCaptureDurationAndDecodeCache(t *testing.T) {
	for _, delta := range []float64{-52, 52} {
		if verifyDurationTolerance(11621+delta, 11621) == nil {
			t.Fatalf("missed %.1fs drift", delta)
		}
	}
	if verifyDurationTolerance(11621.4, 11621) != nil {
		t.Fatal("failed normal rounding")
	}
	ctx := WithDecodeCache(context.Background())
	path := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Value(decodeKey{}).(*decodedFiles).files[path] = info
	if !DecodeVerified(ctx, path) || DecodeVerified(WithDecodeCache(ctx), path) {
		t.Fatal("cache scope")
	}
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if DecodeVerified(ctx, path) {
		t.Fatal("accepted changed file")
	}
}
