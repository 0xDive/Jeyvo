package mediaverify

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSeekCheckRejectsMP4WithReadableMetadataButUnreadableFrames(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg missing")
	}
	if _, e := exec.LookPath("ffprobe"); e != nil {
		t.Skip("FFprobe missing")
	}
	path := filepath.Join(t.TempDir(), "movie.mp4")
	output, e := exec.Command("ffmpeg", "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=12:duration=8", "-c:v", "mpeg4", "-g", "12", "-movflags", "+faststart", "-y", path).CombinedOutput()
	if e != nil {
		t.Fatalf("fixture: %v %s", e, output)
	}
	baseline, e := Verify(context.Background(), path, 0)
	if e != nil || baseline.Status != "verified" {
		t.Fatalf("baseline: %+v, %v", baseline, e)
	}
	if count, err := VerifySeek(context.Background(), path, baseline.DurationSeconds); err != nil || count < 3 {
		t.Fatalf("healthy file cannot seek: %d %v", count, err)
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	// Preserve moov/ftyp/index but trash encoded mdat bytes. FFprobe's
	// superficial metadata probe still calls this a playable movie.
	for at := 0; at+8 < len(b); {
		length := int(binary.BigEndian.Uint32(b[at : at+4]))
		typ := string(b[at+4 : at+8])
		head := 8
		if length == 1 {
			length = int(binary.BigEndian.Uint64(b[at+8 : at+16]))
			head = 16
		}
		if length < 8 || at+length > len(b) {
			t.Fatal("invalid fixture boxes")
		}
		if typ == "mdat" {
			for i := at + head; i < at+length; i++ {
				b[i] = 0
			}
			break
		}
		at += length
	}
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	metadata, e := Verify(context.Background(), path, 0)
	if e != nil || metadata.Status != "verified" {
		t.Fatalf("fixture must have readable metadata: %+v %v", metadata, e)
	}
	if _, e = VerifySeek(context.Background(), path, metadata.DurationSeconds); e == nil {
		t.Fatal("unseekable movie falsely verified")
	}
}

func TestSeekCheckWithoutFFmpegNotClaimedSuccessful(t *testing.T) {
	t.Setenv("JEYVO_FFMPEG", filepath.Join(t.TempDir(), "does-not-exist"))
	_, err := VerifySeek(context.Background(), "source.mp4", 120)
	if !errors.Is(err, ErrSeekCheckUnavailable) {
		t.Fatalf("missing binary: %v", err)
	}
}
