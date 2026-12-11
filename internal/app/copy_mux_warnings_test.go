package app

import "testing"

func TestWarningsThatQuickTimeCannotSilentlyAccept(t *testing.T) {
	for _, v := range []string{
		"[mp4 @ 0x111] Non-monotonous DTS in output stream 0:0; previous: 124, current: 1; changing to 125.",
		"[mpegts] Packet corrupt (stream = 0, dts = 0).",
		"PES packet size mismatch",
		"Application provided invalid, non monotonically increasing dts to muxer",
		"[mp4 @ 0xabc] pts has no value",
		"[aost#0:1/copy] Non-monotonic DTS; previous: 64512, current: 64000",
		"[mp4 @ 0xabc] Packet duration: 119866864345 / dts: 126628226001 in stream 0 is out of range",
	} {
		if fatalCopyMuxWarning(v) == "" {
			t.Errorf("missed timebase/corruption warning: %s", v)
		}
	}
	for _, v := range []string{"frame=500 fps=0.0 time=00:00:02.04 bitrate=2000kbits/s", "[mp4] Starting second pass: moving the moov atom to the beginning of the file", "sample value is out of range"} {
		if s := fatalCopyMuxWarning(v); s != "" {
			t.Fatalf("rejected harmless FFmpeg progress: %s", s)
		}
	}
}
