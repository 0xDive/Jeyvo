package media

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeTSRemux(t *testing.T) {
	for _, name := range []string{"avc_aac.ts", "high_bframes.ts"} {
		fixture, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{"mp4", "mov"} {
			t.Run(name+"_"+ext, func(t *testing.T) {
				src := filepath.Join(t.TempDir(), "stream.ts")
				// Repeated HLS segments may reset their time base; preserve both.
				if err := os.WriteFile(src, bytes.Repeat(fixture, 2), 0600); err != nil {
					t.Fatal(err)
				}
				target := strings.TrimSuffix(src, filepath.Ext(src)) + "." + ext
				sz, err := RemuxTS(src, target, ext)
				if err != nil {
					t.Fatal(err)
				}
				if sz < 1000 {
					t.Fatalf("suspicious result size: %d", sz)
				}
				if _, err := os.Stat(src); err != nil {
					t.Fatal("source was removed", err)
				}
				f, err := os.ReadFile(target)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Contains(f, []byte("moov")) || !bytes.Contains(f, []byte("avcC")) || !bytes.Contains(f, []byte("esds")) {
					t.Fatal("missing codec or movie metadata")
				}
				if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
					b, err := exec.Command(ffprobe, "-v", "error", "-count_frames", "-show_entries", "stream=codec_type,codec_name,width,height,sample_rate,channels,duration,nb_read_frames", "-show_entries", "format=duration", "-of", "json", target).CombinedOutput()
					if err != nil {
						t.Fatalf("ffprobe failed: %v: %s", err, b)
					}
					var d struct {
						Streams []struct {
							CodecName    string `json:"codec_name"`
							Width        int    `json:"width"`
							Height       int    `json:"height"`
							SampleRate   string `json:"sample_rate"`
							NbReadFrames string `json:"nb_read_frames"`
						} `json:"streams"`
					}
					if err = json.Unmarshal(b, &d); err != nil {
						t.Fatal(err)
					}
					if len(d.Streams) != 2 || d.Streams[0].CodecName != "h264" || d.Streams[1].CodecName != "aac" {
						t.Fatalf("tracks missing: %s", b)
					}
					width, height, sampleRate := 160, 90, "32000"
					if name == "high_bframes.ts" {
						width, height, sampleRate = 320, 180, "48000"
					}
					if d.Streams[0].Width != width || d.Streams[0].Height != height || d.Streams[1].SampleRate != sampleRate {
						t.Fatalf("bad codec metadata: %s", b)
					}
					expected := "32"
					if name == "high_bframes.ts" {
						expected = "96"
					}
					if d.Streams[0].NbReadFrames != expected {
						t.Fatalf("video frames lost during remux: got %s, expected %s", d.Streams[0].NbReadFrames, expected)
					}
					if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
						b, err := exec.Command(ffmpeg, "-v", "error", "-i", target, "-f", "null", "-").CombinedOutput()
						if err != nil {
							t.Fatalf("ffmpeg cannot decode remuxed file: %v %s", err, b)
						}
					}
				}
			})
		}
	}
}

func TestNativeTSRemuxRetainsFailedSource(t *testing.T) {
	src := filepath.Join(t.TempDir(), "bad.ts")
	if err := os.WriteFile(src, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	dest := strings.TrimSuffix(src, filepath.Ext(src)) + ".mp4"
	if _, err := RemuxTS(src, dest, "mp4"); err == nil {
		t.Fatal("accepted invalid TS")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("TS lost", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("corrupt mp4 left on disk")
	}
	if _, err := os.Stat(dest + ".remux.part"); !os.IsNotExist(err) {
		t.Fatal("temporary output left on disk")
	}
	if _, err := RemuxTS(src, strings.TrimSuffix(src, ".ts")+".avi", "avi"); err == nil {
		t.Fatal("accepted unsupported output")
	}
}
