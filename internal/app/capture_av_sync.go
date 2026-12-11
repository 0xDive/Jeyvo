package app

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
)

// Independent HLS audio and video playlists do not necessarily begin at the
// same media timestamp. Unlike TS, ADTS has no container timestamp: when a
// packed-AAC ID3 clock is removed, a normal remux starts the audio at t=0.
// These helpers never modify the source media. They only permit a bounded,
// explicitly verified input delay during the final (copy-only) MP4 mux.
const maxPairedClockSkew90k = 30 * 90000
const maxTSVideoPTSProbe = 4 << 20

type captureAVSync struct {
	Verified   bool
	DelayTrack string // "video", "audio", or empty for clocks within one tick
	DelayTicks uint64
	Reason     string
}

func (s captureAVSync) seconds() float64 { return float64(s.DelayTicks) / 90000 }

// The start of a PES for a video stream (stream_id E0..EF) carries its first
// presentation timestamp. Bound probing even on multi-day TS captures. For
// unsupported TS packetization or missing PTS, no alignment is invented.
func firstVideoPTS90k(path string) (uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return 0, errors.New("video TS is not a regular file")
	}
	if st.Size() < 188 {
		return 0, errors.New("TS file is too short")
	}
	limit := st.Size()
	if limit > maxTSVideoPTSProbe {
		limit = maxTSVideoPTSProbe
	}
	limit -= limit % 188
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, limit), 64<<10)
	pkt := make([]byte, 188)
	for n := int64(0); n < limit; n += 188 {
		if _, err := io.ReadFull(r, pkt); err != nil {
			return 0, err
		}
		if pkt[0] != 0x47 || pkt[1]&0x80 != 0 || (pkt[3]>>4)&3 == 0 || pkt[3]&0xc0 != 0 {
			return 0, errors.New("invalid or encrypted video TS")
		}
		if pkt[1]&0x40 == 0 || (pkt[3]>>4)&1 == 0 {
			continue
		}
		pos := 4
		if pkt[3]&0x20 != 0 {
			n := int(pkt[4])
			if n > 183 || 5+n > 188 {
				return 0, errors.New("malformed TS adaptation field")
			}
			pos = 5 + n
		}
		if pos+14 > 188 || !bytes.Equal(pkt[pos:pos+3], []byte{0, 0, 1}) || pkt[pos+3] < 0xe0 || pkt[pos+3] > 0xef {
			continue
		}
		if pkt[pos+6]&0xc0 != 0x80 || (pkt[pos+7]&0xc0) != 0x80 && (pkt[pos+7]&0xc0) != 0xc0 || pkt[pos+8] < 5 {
			continue
		}
		p := pkt[pos+9 : pos+14]
		if p[0]>>4 != 2 && p[0]>>4 != 3 || p[0]&1 == 0 || p[2]&1 == 0 || p[4]&1 == 0 {
			continue
		}
		return readTSClock(p), nil
	}
	return 0, errors.New("first video PES PTS not found in bounded TS prefix")
}

// Decide whether the ID3 audio clock and video PES PTS demonstrably share a
// nearby 33-bit MPEG time base. Large differences are commonly *different*
// clock epochs, not real offsets. Never apply such a speculative correction.
func planCaptureAVSync(videoPath, audioPath string) captureAVSync {
	unavailable := func(reason string) captureAVSync { return captureAVSync{Reason: reason} }
	if captureSourceExtension(videoPath) != ".ts" || captureSourceExtension(audioPath) != ".aac" {
		return unavailable("clock comparison only supported for TS video + packed AAC")
	}
	checkpoint, err := loadSegmentCheckpoint(audioPath)
	if err != nil {
		return unavailable("authenticated AAC clock checkpoint missing: " + err.Error())
	}
	if checkpoint.PackedAudioFirstClock == nil {
		return unavailable("first AAC fragment has no HLS ID3 transport clock")
	}
	st, err := os.Stat(audioPath)
	if err != nil || !st.Mode().IsRegular() || checkpoint.Bytes != st.Size() {
		return unavailable("audio source differs from clock checkpoint")
	}
	f, err := os.Open(audioPath)
	if err != nil {
		return unavailable("cannot open audio source")
	}
	verified := validateCheckpointTail(f, checkpoint)
	_ = f.Close()
	if verified != nil {
		return unavailable("AAC checkpoint digest mismatch")
	}
	videoPTS, err := firstVideoPTS90k(videoPath)
	if err != nil {
		return unavailable("video PTS unavailable: " + err.Error())
	}
	return planAVSyncClocks(videoPTS, *checkpoint.PackedAudioFirstClock)
}

func planAVSyncClocks(videoPTS, audioClock uint64) captureAVSync {
	if videoPTS >= tsClockModulo || audioClock >= tsClockModulo {
		return captureAVSync{Reason: "invalid HLS 33-bit timestamp"}
	}
	forward := (audioClock + tsClockModulo - videoPTS) % tsClockModulo
	backward := (videoPTS + tsClockModulo - audioClock) % tsClockModulo
	if forward > maxPairedClockSkew90k && backward > maxPairedClockSkew90k {
		return captureAVSync{Reason: fmt.Sprintf("audio/video 90 kHz epochs differ by more than %ds", maxPairedClockSkew90k/90000)}
	}
	if forward <= backward {
		return captureAVSync{Verified: true, DelayTrack: "audio", DelayTicks: forward}
	}
	return captureAVSync{Verified: true, DelayTrack: "video", DelayTicks: backward}
}
