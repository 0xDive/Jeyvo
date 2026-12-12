package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The production failure reported a 8587596032 DTS difference. The second
// timestamp had moved backwards by 2338560 ticks (25.98 seconds) while the
// remuxer accidentally added the entire 2^33 MPEG-TS clock epoch.
func TestNormalizeClockBackwardsResetIsNotWrap(t *testing.T) {
	track := &mediaTrack{timescale: 90_000}
	if got := track.normalizeClock(1836355470, 3000); got != 1836355470 {
		t.Fatal(got)
	}
	before := track.normalizeClock(1836358470, 3000)
	after := track.normalizeClock(1834019910, 3000)
	if after != before+3000 {
		t.Fatalf("reset incorrectly interpreted as 2^33 clock wrap: before %d, after %d (delta %d)", before, after, after-before)
	}
	if next := track.normalizeClock(1834022910, 3000); next != after+3000 {
		t.Fatalf("timestamps not continuous after reset: %d -> %d", after, next)
	}
	samples := &mediaTrack{video: true, samples: []mediaSample{
		{dts: before - 3000}, {dts: before}, {dts: after}, {dts: after + 3000},
	}}
	if _, _, err := sampleDurations(samples); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeClockGenuineMPEGTSWrap(t *testing.T) {
	const full = int64(1) << 33
	track := &mediaTrack{timescale: 90_000}
	start := track.normalizeClock(full-12_000, 3000)
	before := track.normalizeClock(full-9000, 3000)
	after := track.normalizeClock(0, 9000)
	if before != start+3000 || after != full {
		t.Fatalf("real 2^33 wrap should be unwrapped: start=%d before=%d after=%d", start, before, after)
	}
	if next := track.normalizeClock(3000, 3000); next != full+3000 {
		t.Fatal(next)
	}
}

func TestNormalizeClockLargeForwardDiscontinuity(t *testing.T) {
	track := &mediaTrack{timescale: 90_000}
	before := track.normalizeClock(100_000, 3000)
	after := track.normalizeClock(100_000+int64(5*60*90_000), 3000)
	if after-before > 15*90_000 {
		t.Fatalf("large ad/discontinuity should not make an empty five-minute gap: %d", after-before)
	}
}

// Apply a constant offset to PES timestamps but not video/audio data, so
// synthetic segments represent a Twitch reconnect with clock reset. MPEG-TS
// timestamps are 33-bit and the PTS/DTS prefix bits and marker bits are kept.
func shiftTransportClock(t *testing.T, data []byte, offset int64) []byte {
	t.Helper()
	if len(data)%188 != 0 {
		t.Fatal("invalid fixture TS length")
	}
	out := append([]byte(nil), data...)
	const mask = (int64(1) << 33) - 1
	changeTime := func(p []byte) {
		time := (pesTime(p) + offset) & mask
		marker := p[0] & 0xf0
		p[0] = marker | byte((time>>29)&0x0e) | 1
		p[1] = byte(time >> 22)
		p[2] = byte(time>>14)&0xfe | 1
		p[3] = byte(time >> 7)
		p[4] = byte(time<<1)&0xfe | 1
	}
	changed := 0
	for i := 0; i < len(out); i += 188 {
		p := out[i : i+188]
		if p[0] != 0x47 || p[1]&0x40 == 0 || p[3]&0x10 == 0 {
			continue
		}
		start := 4
		if p[3]&0x20 != 0 {
			start += 1 + int(p[4])
		}
		if start+19 > 188 {
			continue
		}
		payload := p[start:]
		if payload[0] != 0 || payload[1] != 0 || payload[2] != 1 {
			continue
		}
		if payload[7]&0x80 != 0 {
			changeTime(payload[9:14])
			changed++
		}
		if payload[7]&0xc0 == 0xc0 {
			changeTime(payload[14:19])
		}
	}
	if changed == 0 {
		t.Fatal("fixture had no PES timestamps")
	}
	return out
}

func TestRemuxTSWithClockResetInsideSinglePart(t *testing.T) {
	// A single TS capture may contain several independent HLS discontinuities.
	// joinNext is only set across files and cannot help a reset inside a file.
	for _, fixture := range []string{"avc_aac.ts", "high_bframes.ts"} {
		t.Run(fixture, func(t *testing.T) {
			original, err := os.ReadFile(filepath.Join("testdata", fixture))
			if err != nil {
				t.Fatal(err)
			}
			// These offsets reproduce the 1,836,358,470 -> 1,834,019,910
			// backwards jump from the user report, but with a full AVC/AAC
			// file on either side of the reset.
			first := shiftTransportClock(t, original, 1_836_000_000)
			second := shiftTransportClock(t, original, 1_833_660_000)
			source := filepath.Join(t.TempDir(), "twitch.ts")
			if err := os.WriteFile(source, append(first, second...), 0600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(filepath.Dir(source), "result.mp4")
			if _, err := RemuxTS(source, target, "mp4"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(source); err != nil {
				t.Fatalf("source was lost: %v", err)
			}
			if probe, err := exec.LookPath("ffprobe"); err == nil {
				result, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", target).CombinedOutput()
				if err != nil {
					t.Fatalf("ffprobe: %v, %s", err, result)
				}
				if strings.ReplaceAll(string(result), "\r\n", "\n") != "h264\naac\n" {
					t.Fatalf("unexpected codecs: %q", result)
				}
			}
			if decode, err := exec.LookPath("ffmpeg"); err == nil {
				result, err := exec.Command(decode, "-v", "error", "-i", target, "-f", "null", "-").CombinedOutput()
				if err != nil {
					t.Fatalf("failed to decode muxed file: %v, %s", err, result)
				}
			}
		})
	}
}

// Multiple small (sub-30s) HLS clock jumps caused files with 4h of
// frames to advertise 9h of playback and freeze on some players.
func TestTSForwardDiscontinuityDoesNotAddEmptyMinutes(t *testing.T) {
	original, err := os.ReadFile(filepath.Join("testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	// The original 2s part followed by a fresh 2s part whose PTS/DTS jumped
	// 19 seconds into the future. Previously the remuxer kept this gap.
	first := shiftTransportClock(t, original, 50_000_000)
	second := shiftTransportClock(t, original, 50_000_000+19*90_000)
	path := filepath.Join(t.TempDir(), "jump.ts")
	if err := os.WriteFile(path, append(first, second...), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(path), "output.mp4")
	if _, err := RemuxTS(path, target, "mp4"); err != nil {
		t.Fatal(err)
	}
	if probe, err := exec.LookPath("ffprobe"); err == nil {
		output, err := exec.Command(probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", target).CombinedOutput()
		if err != nil {
			t.Fatalf("probe: %v %s", err, output)
		}
		seconds, e := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
		if e != nil || seconds < 3 || seconds > 6 {
			t.Fatalf("unexpected timeline %.3f seconds: %s", seconds, output)
		}
	}
	if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
		output, err := exec.Command(ffmpeg, "-v", "error", "-xerror", "-i", target, "-f", "null", "-").CombinedOutput()
		if err != nil || len(strings.TrimSpace(string(output))) > 0 {
			t.Fatalf("remuxed video cannot decode: %v %s", err, output)
		}
	}
}

func TestTSAudioVideoOriginMismatchCannotCreateHoursOfFreeze(t *testing.T) {
	original, err := os.ReadFile(filepath.Join("testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	// A new rendition starts its AAC track five hours away from video PTS.
	// The native mux must refuse to turn that offset into an MP4 edit list.
	withSkew := shiftTransportClock(t, original, 5*60*60*90_000)
	for at := 0; at < len(original); at += 188 {
		a, b := original[at:at+188], withSkew[at:at+188]
		if a[1]&0x40 == 0 || a[3]&0x10 == 0 {
			continue
		}
		start := 4
		if a[3]&0x20 != 0 {
			start += 1 + int(a[4])
		}
		if start+19 > 188 || a[start] != 0 || a[start+1] != 0 || a[start+2] != 1 || a[start+3]&0xf0 != 0xe0 {
			continue
		}
		copy(b[start+9:start+14], a[start+9:start+14])
		if a[start+7]&0xc0 == 0xc0 {
			copy(b[start+14:start+19], a[start+14:start+19])
		}
	}
	source := filepath.Join(t.TempDir(), "drift.ts")
	if err := os.WriteFile(source, withSkew, 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(source), "out.mp4")
	if _, err := RemuxTS(source, target, "mp4"); err == nil || !strings.Contains(err.Error(), "PTS/DTS дорожек") {
		t.Fatalf("accepted a multi-hour audio/video gap: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("original TS was lost: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("corrupted output published: %v", err)
	}
}
