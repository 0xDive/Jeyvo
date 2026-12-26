package media

// Self-contained MPEG-TS (H.264/AVC + AAC/ADTS) -> MP4/MOV remuxer.
// Only container bytes and H.264 NALU framing are changed. No decoding,
// re-encoding, external executables or non-standard Go modules are involved.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxPESSize = 32 << 20

type mediaSample struct {
	offset uint64
	size   uint32
	dts    int64 // in track timescale
	pts    int64
	key    bool
}

type mediaTrack struct {
	video      bool
	id         uint32
	pid        uint16
	timescale  uint32
	width      uint16
	height     uint16
	sps        []byte
	pps        []byte
	objectType uint8
	channel    uint8
	asc        [2]byte
	samples    []mediaSample
	lastDTS90  int64
	lastRaw90  int64 // previous unadjusted 33-bit PES timestamp
	clockShift int64
	hasClock   bool
	joinNext   bool
	maxPTS90   int64
	hasPTS     bool
}

type nativeRemuxer struct {
	file             *os.File
	writer           *bufio.Writer
	writeOffset      uint64
	video            *mediaTrack
	audio            *mediaTrack
	streams          map[uint16]byte
	pmtPID           uint16
	pending          map[uint16][]byte
	psi              map[uint16][]byte
	unsupportedAudio []byte
	// Check-only mode reuses the same TS/PES/Annex B parser as the muxer,
	// but never creates video or collects per-frame indexes.
	checkOnly bool
	// Optional for archives downloaded before segment boundaries were saved.
	scan *tsBoundaryScan
}

// remuxTS performs a lossless container change. The output is written to a
// temporary file, verified structurally and renamed only after Sync/Close.
// The source is NEVER removed here: the caller must first persist its new
// path in the recording database, and only then may remove the source.
func RemuxTS(source, target, container string) (int64, error) {
	return RemuxTSInputs([]string{source}, target, container)
}

// remuxTSInputs combines successive TS recording chunks directly in the MP4
// muxer. Unlike byte-concatenating MP4 files, this maintains one MP4 sample
// index and resets media clocks across reconnects/ad gaps.
func RemuxTSInputs(sources []string, target, container string) (int64, error) {
	return RemuxTSInputsContext(context.Background(), sources, target, container)
}

func RemuxTSInputsContext(ctx context.Context, sources []string, target, container string) (int64, error) {
	return RemuxTSInputsProgressContext(ctx, sources, target, container, nil)
}

// RemuxTSInputsProgressContext exposes the native muxer's input byte progress
// without requiring FFmpeg. Progress never reveals local paths or media URLs.
func RemuxTSInputsProgressContext(ctx context.Context, sources []string, target, container string, report ByteProgress) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(sources) == 0 {
		return 0, errors.New("нет исходных TS файлов")
	}
	source := sources[0]
	for _, path := range sources {
		if !strings.HasSuffix(strings.ToLower(path), ".ts") {
			return 0, fmt.Errorf("не TS файл: %s", filepath.Base(path))
		}
		if filepath.Clean(path) == filepath.Clean(target) {
			return 0, errors.New("источник и результат совпадают")
		}
	}
	if container != "mp4" && container != "mov" {
		return 0, errors.New("контейнер должен быть mp4 или mov")
	}
	if !strings.HasSuffix(strings.ToLower(source), ".ts") {
		return 0, errors.New("ожидался .ts")
	}
	if filepath.Clean(source) == filepath.Clean(target) {
		return 0, errors.New("источник и результат совпадают")
	}
	var totalBytes int64
	for _, src := range sources {
		st, err := os.Stat(src)
		if err != nil {
			return 0, err
		}
		if !st.Mode().IsRegular() {
			return 0, errors.New("исходный TS не является обычным файлом")
		}
		totalBytes += st.Size()
	}
	if report != nil {
		report(0, totalBytes)
	}
	if _, err := os.Stat(target); err == nil {
		return 0, errors.New("целевой файл уже существует, замена запрещена")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0750); err != nil {
		return 0, err
	}
	output, err := os.OpenFile(target+".remux.part", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0640)
	if err != nil {
		return 0, err
	}
	temp := output.Name()
	defer os.Remove(temp)
	open := true
	defer func() {
		if open {
			output.Close()
		}
	}()

	ftyp := buildFtyp(container)
	if _, err = output.Write(ftyp); err != nil {
		return 0, err
	}
	// Large-size mdat allows arbitrary-size video without an extra disk copy.
	mdatAt, err := output.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err = output.Write(append(append([]byte{0, 0, 0, 1}, []byte("mdat")...), make([]byte, 8)...)); err != nil {
		return 0, err
	}

	// Writing each AAC/video sample with a separate Seek+Write syscall becomes
	// extremely expensive for hours-long archives (hundreds of thousands of
	// samples). A buffered, append-only writer preserves exact MP4 offsets
	// while avoiding those per-frame filesystem calls.
	r := &nativeRemuxer{file: output, writer: bufio.NewWriterSize(output, 1<<20), writeOffset: uint64(mdatAt + 16), streams: make(map[uint16]byte), pending: make(map[uint16][]byte), psi: make(map[uint16][]byte)}
	var bytesRead int64
	for index, path := range sources {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		input, openErr := os.Open(path)
		if openErr != nil {
			return 0, openErr
		}
		if index > 0 {
			if r.video != nil {
				r.video.joinNext = true
			}
			if r.audio != nil {
				r.audio.joinNext = true
			}
		}
		reader := &countingProgressReader{source: input, done: &bytesRead, total: totalBytes, callback: report}
		decodeErr := r.decodeTS(contextReader{ctx, reader})
		closeErr := input.Close()
		if decodeErr != nil {
			return 0, fmt.Errorf("%s: %w", filepath.Base(path), decodeErr)
		}
		if closeErr != nil {
			return 0, closeErr
		}
		// decodeTS flushes the final PES; it must not be replayed by a new chunk.
		clear(r.pending)
	}
	tracks := []*mediaTrack{}
	if r.video != nil && len(r.video.samples) > 0 {
		tracks = append(tracks, r.video)
	}
	if r.audio != nil && len(r.audio.samples) > 0 {
		tracks = append(tracks, r.audio)
	}
	if len(r.unsupportedAudio) > 0 {
		return 0, fmt.Errorf("в TS присутствуют неподдерживаемые аудиодорожки (PMT stream types %x); оставлен исходный TS", r.unsupportedAudio)
	}
	if len(tracks) == 0 {
		return 0, errors.New("в TS нет поддерживаемых H.264/AAC дорожек")
	}
	if r.video == nil || len(r.video.samples) == 0 || len(r.video.sps) == 0 || len(r.video.pps) == 0 {
		return 0, errors.New("нет пригодной H.264 видеодорожки с SPS/PPS")
	}
	if r.audio != nil && len(r.audio.samples) == 0 {
		return 0, errors.New("AAC дорожка присутствует, но аудиосэмплы не найдены")
	}
	for _, track := range tracks {
		if len(track.samples) > 0xffffffff {
			return 0, errors.New("слишком много семплов")
		}
	}
	if err := r.writer.Flush(); err != nil {
		return 0, err
	}
	dataEnd, err := output.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err = output.Seek(mdatAt+8, io.SeekStart); err != nil {
		return 0, err
	}
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(dataEnd-mdatAt))
	if _, err = output.Write(b[:]); err != nil {
		return 0, err
	}
	if _, err = output.Seek(dataEnd, io.SeekStart); err != nil {
		return 0, err
	}
	moov, err := buildMoov(tracks)
	if err != nil {
		return 0, err
	}
	if _, err = output.Write(moov); err != nil {
		return 0, err
	}
	if err = output.Sync(); err != nil {
		return 0, err
	}
	if err = output.Close(); err != nil {
		return 0, err
	}
	open = false
	stat, err := os.Stat(temp)
	if err != nil {
		return 0, err
	}
	if stat.Size() <= int64(len(ftyp)+16)+int64(len(moov)) {
		return 0, errors.New("некорректный пустой результат")
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err = os.Rename(temp, target); err != nil {
		return 0, err
	}
	if report != nil {
		report(totalBytes, totalBytes)
	}
	return stat.Size(), nil
}

func (r *nativeRemuxer) decodeTS(input io.Reader) error {
	br := bufio.NewReaderSize(input, 256*1024)
	var packet [188]byte
	packets := 0
	for {
		_, err := io.ReadFull(br, packet[:])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("неполный TS-пакет: %w", err)
		}
		packets++
		if packet[0] != 0x47 {
			return fmt.Errorf("потеря TS-синхронизации, пакет %d", packets)
		}
		if packet[1]&0x80 != 0 {
			return fmt.Errorf("TS transport error на пакете %d", packets)
		}
		pid := uint16(packet[1]&0x1f)<<8 | uint16(packet[2])
		mode := packet[3] >> 4 & 3
		if mode == 0 {
			return errors.New("недопустимые флаги TS")
		}
		if mode&1 == 0 {
			continue
		}
		pos := 4
		if mode&2 != 0 {
			pos += 1 + int(packet[4])
			if pos > 188 {
				return errors.New("повреждённое поле адаптации TS")
			}
		}
		if pos >= 188 {
			continue
		}
		payload := packet[pos:]
		start := packet[1]&0x40 != 0
		if r.scan != nil && pid == 0 && start {
			r.scan.pat = int64(packets-1) * 188
		}
		if pid == 0 || (r.pmtPID != 0 && pid == r.pmtPID) {
			if err := r.consumePSI(pid, start, payload); err != nil {
				return err
			}
			continue
		}
		if _, ok := r.streams[pid]; !ok {
			continue
		}
		if start {
			if buf := r.pending[pid]; len(buf) > 0 {
				if err := r.processScannedPES(pid, buf); err != nil {
					return err
				}
			}
			if r.scan != nil {
				r.scan.pes[pid] = r.scan.pat
			}
			r.pending[pid] = r.pending[pid][:0]
		}
		if _, ok := r.pending[pid]; !ok {
			continue
		}
		if len(r.pending[pid])+len(payload) > maxPESSize {
			return errors.New("PES больше предела 32 МиБ")
		}
		r.pending[pid] = append(r.pending[pid], payload...)
	}
	if packets == 0 {
		return errors.New("пустой TS")
	}
	for pid, payload := range r.pending {
		if err := r.processScannedPES(pid, payload); err != nil {
			return err
		}
	}
	return nil
}

func (r *nativeRemuxer) consumePSI(pid uint16, start bool, payload []byte) error {
	if start {
		if len(payload) == 0 {
			return nil
		}
		pointer := int(payload[0])
		payload = payload[1:]
		if pointer > len(payload) {
			return errors.New("неверный указатель PAT/PMT")
		}
		// A new PSI section begins at pointer; HLS normally has one section
		// per TS packet, but also support sections spanning multiple packets.
		if pointer > 0 && len(r.psi[pid]) > 0 {
			r.psi[pid] = append(r.psi[pid], payload[:pointer]...)
			if err := r.finishPSI(pid); err != nil {
				return err
			}
		}
		payload = payload[pointer:]
		r.psi[pid] = nil
	}
	if len(payload) == 0 {
		return nil
	}
	if len(r.psi[pid]) > 4096 {
		return errors.New("PSI section слишком большая")
	}
	r.psi[pid] = append(r.psi[pid], payload...)
	return r.finishPSI(pid)
}

func (r *nativeRemuxer) finishPSI(pid uint16) error {
	b := r.psi[pid]
	if len(b) < 3 {
		return nil
	}
	if b[0] == 0xff {
		r.psi[pid] = nil
		return nil
	}
	size := 3 + int(b[1]&0x0f)<<8 + int(b[2])
	if size < 12 || size > 4096 {
		return errors.New("неверная длина PSI")
	}
	if len(b) < size {
		return nil
	}
	sec := b[:size]
	// MPEG-TS CRC: section last four bytes are CRC32.
	if pid == 0 && sec[0] == 0x00 {
		for p := 8; p+4 <= len(sec)-4; p += 4 {
			if sec[p] == 0 && sec[p+1] == 0 {
				continue
			}
			r.pmtPID = uint16(sec[p+2]&0x1f)<<8 | uint16(sec[p+3])
			break
		}
	} else if pid == r.pmtPID && sec[0] == 0x02 {
		if len(sec) < 16 {
			return errors.New("повреждённая PMT")
		}
		start := 12 + int(sec[10]&0x0f)<<8 + int(sec[11])
		if start > len(sec)-4 {
			return errors.New("неверная PMT program_info_length")
		}
		for p := start; p+5 <= len(sec)-4; {
			typ := sec[p]
			trackPID := uint16(sec[p+1]&0x1f)<<8 | uint16(sec[p+2])
			esLen := int(sec[p+3]&0x0f)<<8 + int(sec[p+4])
			p += 5 + esLen
			if p > len(sec)-4 {
				return errors.New("PMT ES info вышел за границы")
			}
			switch typ {
			case 0x1b: // H.264/AVC
				if r.video == nil {
					r.video = &mediaTrack{video: true, id: 1, pid: trackPID, timescale: 90000}
					r.streams[trackPID] = typ
				}
			case 0x0f: // AAC with ADTS
				if r.audio == nil {
					r.audio = &mediaTrack{id: 2, pid: trackPID}
					r.streams[trackPID] = typ
				} else if r.audio.pid != trackPID {
					r.unsupportedAudio = append(r.unsupportedAudio, typ)
				}
			case 0x03, 0x04, 0x06, 0x11, 0x80, 0x81, 0x87: // MPEG Audio, private/AC-3, LATM
				r.unsupportedAudio = append(r.unsupportedAudio, typ)
			}
		}
	}
	r.psi[pid] = nil
	return nil
}

func pesTime(b []byte) int64 {
	return int64(b[0]&0x0e)<<29 | int64(binary.BigEndian.Uint16(b[1:3])>>1)<<15 | int64(binary.BigEndian.Uint16(b[3:5])>>1)
}

func (r *nativeRemuxer) processPES(pid uint16, pes []byte) error {
	if len(pes) == 0 {
		return nil
	}
	if len(pes) < 14 || !bytes.Equal(pes[:3], []byte{0, 0, 1}) {
		return errors.New("повреждённый заголовок PES")
	}
	if pes[6]&0xc0 != 0x80 {
		return errors.New("неподдерживаемый формат PES")
	}
	packetLen := int(binary.BigEndian.Uint16(pes[4:6]))
	if packetLen > 0 {
		if packetLen+6 > len(pes) {
			return errors.New("обрезанный PES пакет")
		}
		pes = pes[:packetLen+6]
	}
	hLen := 9 + int(pes[8])
	if hLen > len(pes) {
		return errors.New("неполный заголовок PES")
	}
	if pes[7]&0x80 == 0 || len(pes) < 14 {
		return errors.New("PES не содержит PTS")
	}
	pts := pesTime(pes[9:14])
	dts := pts
	if pes[7]&0xc0 == 0xc0 {
		if len(pes) < 19 {
			return errors.New("PES DTS повреждён")
		}
		dts = pesTime(pes[14:19])
	}
	if r.scan != nil && r.scan.gaps != nil {
		r.scan.gaps.observe(pid, r.video != nil && pid == r.video.pid, r.scan.pes[pid], dts)
	}
	payload := pes[hLen:]
	if r.video != nil && pid == r.video.pid {
		return r.writeAVC(payload, pts, dts)
	}
	if r.audio != nil && pid == r.audio.pid {
		return r.writeAAC(payload, pts)
	}
	return nil
}

// MPEG-TS timestamps are modulo 2^33 at 90 kHz. A reconnect or an HLS
// discontinuity can also move a clock BACKWARDS by seconds or minutes, which
// must NOT be mistaken for a 2^33 wrap (~26.5 hours). Rebase discontinuities
// onto the preceding sample without transcoding the media.
func (t *mediaTrack) normalizeClock(raw, expected int64) int64 {
	const (
		fullClock      = int64(1) << 33
		resetThreshold = 30_000 // >333ms backwards is a source discontinuity
		// A stream can jump forward by 5-25 seconds at every HLS ad or
		// discontinuity. Preserving those jumps produces hours of empty MP4
		// timeline and an apparent frozen recording. Real video/audio frames
		// in one track should not have multi-second DTS gaps.
		maxGap     = 2 * 90_000
		wrapWindow = 2 * 60 * 90_000
	)
	if !t.hasClock {
		t.hasClock = true
		t.joinNext = false
		t.lastDTS90 = raw
		t.lastRaw90 = raw
		return raw
	}
	if expected <= 0 || expected > 90_000 {
		expected = 3_000
	}
	if t.joinNext {
		t.joinNext = false
		current := t.lastDTS90 + expected
		t.clockShift = current - raw
		t.lastDTS90 = current
		t.lastRaw90 = raw
		return current
	}

	current := raw + t.clockShift
	if current < t.lastDTS90-resetThreshold {
		// An actual clock rollover can only happen when the RAW timestamp is
		// near 2^33 and the next one is near zero. The wrap-forward interval
		// must also be short; otherwise this is an unrelated clock reset.
		wrapStep := raw + fullClock - t.lastRaw90
		if t.lastRaw90 >= fullClock-wrapWindow && raw < wrapWindow && wrapStep > 0 && wrapStep <= maxGap {
			t.clockShift += fullClock
			current += fullClock
		} else {
			current = t.lastDTS90 + expected
			t.clockShift = current - raw
		}
	} else if current > t.lastDTS90+maxGap {
		// Some HLS playlists omit minutes of ad segments and keep advancing
		// source timestamps. Don't insert an artificial freeze into the MP4.
		current = t.lastDTS90 + expected
		t.clockShift = current - raw
	}
	if current <= t.lastDTS90 {
		current = t.lastDTS90 + expected
		t.clockShift = current - raw
	}
	t.lastRaw90 = raw
	t.lastDTS90 = current
	return current
}

func annexBNALUs(src []byte) ([][]byte, error) {
	// All video samples in TS must be Annex B, with 00 00 01/00 00 00 01 prefixes.
	find := func(start int) (int, int) {
		for i := start; i+3 <= len(src); i++ {
			if src[i] == 0 && src[i+1] == 0 {
				if src[i+2] == 1 {
					return i, 3
				}
				if i+3 < len(src) && src[i+2] == 0 && src[i+3] == 1 {
					return i, 4
				}
			}
		}
		return -1, 0
	}
	at, size := find(0)
	if at < 0 {
		return nil, errors.New("H.264 не содержит Annex B start-code")
	}
	out := [][]byte{}
	for at >= 0 {
		dataStart := at + size
		next, nextSize := find(dataStart)
		stop := len(src)
		if next >= 0 {
			stop = next
		}
		for stop > dataStart && src[stop-1] == 0 {
			stop--
		} // trailing zero padding
		if stop > dataStart {
			out = append(out, src[dataStart:stop])
		}
		at, size = next, nextSize
	}
	return out, nil
}

func (r *nativeRemuxer) writeAVC(payload []byte, rawPTS, rawDTS int64) error {
	t := r.video
	nals, err := annexBNALUs(payload)
	if err != nil {
		return err
	}
	n := bytes.Buffer{}
	key := false
	hasVCL := false
	for _, nal := range nals {
		kind := nal[0] & 0x1f
		switch kind {
		case 7:
			if len(t.sps) > 0 && !bytes.Equal(t.sps, nal) {
				return errSPSChange
			}
			t.sps = append([]byte(nil), nal...)
			continue
		case 8:
			if len(t.pps) > 0 && !bytes.Equal(t.pps, nal) {
				return errPPSChange
			}
			t.pps = append([]byte(nil), nal...)
			continue
		case 9, 12: // Access Unit Delimiter and filler: not needed in MP4
			continue
		case 5:
			key = true
			hasVCL = true
		case 1, 2, 3, 4:
			hasVCL = true
		}
		if len(nal) > 0xffffffff {
			return errors.New("H.264 NALU слишком большая")
		}
		_ = binary.Write(&n, binary.BigEndian, uint32(len(nal)))
		n.Write(nal)
	}
	if r.checkOnly {
		// A change to SPS/PPS was already rejected in the NAL loop above.
		return nil
	}
	if !hasVCL || n.Len() == 0 {
		return nil
	}
	if len(t.sps) > 0 && len(t.pps) > 0 && t.width == 0 {
		w, h, err := parseAVCSize(t.sps)
		if err != nil {
			return err
		}
		t.width, t.height = w, h
	}
	expectedFrame := int64(3000)
	if n := len(t.samples); n >= 2 {
		step := t.samples[n-1].dts - t.samples[n-2].dts
		if step > 0 && step <= 90_000 {
			expectedFrame = step
		}
	}
	joining := t.joinNext && t.hasClock
	dts90 := t.normalizeClock(rawDTS, expectedFrame)
	pts90 := dts90 + (rawPTS-rawDTS+(int64(1)<<33))%(int64(1)<<33)
	// Normal video composition offsets can be negative for some encoders.
	if pts90-dts90 > 9_000_000 {
		pts90 -= int64(1) << 33
	}
	// Malformed PES metadata can claim hours of composition delay even when
	// DTS is continuous. MP4 CTTS stores signed 32-bit offsets and silently
	// wrapping them makes a file seekable by FFprobe but unplayable by users.
	if pts90-dts90 > 10*90_000 || pts90-dts90 < -10*90_000 {
		return fmt.Errorf("аномальный H.264 PTS/DTS сдвиг %.1f сек", float64(pts90-dts90)/90_000)
	}
	if joining && t.hasPTS && pts90 <= t.maxPTS90 {
		// B-frames may be presented after the last decoded frame of the
		// previous chunk. Merely advancing DTS leaves colliding PTS values,
		// even when the MP4 index has monotonically increasing DTS.
		shift := t.maxPTS90 + expectedFrame - pts90
		t.clockShift += shift
		t.lastDTS90 += shift
		dts90 += shift
		pts90 += shift
	}
	if !t.hasPTS || pts90 > t.maxPTS90 {
		t.maxPTS90 = pts90
		t.hasPTS = true
	}
	where := r.writeOffset
	written, err := r.writer.Write(n.Bytes())
	if err != nil {
		return err
	}
	if written != n.Len() {
		return io.ErrShortWrite
	}
	r.writeOffset += uint64(written)
	t.samples = append(t.samples, mediaSample{uint64(where), uint32(written), dts90, pts90, key})
	return nil
}

func (r *nativeRemuxer) writeAAC(payload []byte, rawPTS int64) error {
	t := r.audio
	if len(payload) < 7 {
		return errors.New("пустой или обрезанный AAC PES")
	}
	baseTime := t.normalizeClock(rawPTS, 90_000*1024/48_000)
	frame := int64(0)
	for len(payload) > 0 {
		if len(payload) < 7 || payload[0] != 0xff || payload[1]&0xf0 != 0xf0 || payload[1]&0x06 != 0 {
			return errors.New("AAC без ADTS заголовка или испорченный ADTS")
		}
		profile := (payload[2]>>6)&3 + 1
		freqIndex := (payload[2] >> 2) & 15
		channels := (payload[2]&1)<<2 | ((payload[3] >> 6) & 3)
		sr := adtsRates[freqIndex]
		if profile == 0 || profile > 4 || sr == 0 || channels == 0 || channels > 7 {
			return errors.New("неподдерживаемая AAC ADTS конфигурация")
		}
		if t.timescale == 0 {
			t.timescale = sr
			t.channel = channels
			t.objectType = profile
			t.asc[0] = profile<<3 | freqIndex>>1
			t.asc[1] = freqIndex<<7 | channels<<3
		} else if t.timescale != sr || t.channel != channels || t.objectType != profile {
			return errAACChange
		}
		frameLen := int(payload[3]&3)<<11 | int(payload[4])<<3 | int(payload[5]>>5)
		head := 7
		if payload[1]&1 == 0 {
			head = 9
		}
		if frameLen < head || frameLen > len(payload) {
			return errors.New("неверная длина AAC ADTS кадра")
		}
		if payload[6]&3 != 0 {
			return errors.New("несколько AAC raw data blocks не поддерживаются")
		}
		if r.checkOnly {
			payload = payload[frameLen:]
			frame++
			continue
		}
		data := payload[head:frameLen]
		where := r.writeOffset
		n, err := r.writer.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
		r.writeOffset += uint64(n)
		start := baseTime*int64(sr)/90_000 + frame*1024
		if frame == 0 && len(t.samples) > 0 && start <= t.samples[len(t.samples)-1].dts {
			// Each AAC PES can contain many ADTS frames. A clock reset must
			// advance past all frames, not just the previous PES start.
			shift := t.samples[len(t.samples)-1].dts + 1024 - start
			clockShift := (shift*90_000 + int64(sr)/2) / int64(sr)
			baseTime += clockShift
			t.clockShift += clockShift
			start = baseTime * int64(sr) / 90_000
		}
		t.samples = append(t.samples, mediaSample{uint64(where), uint32(n), start, start, true})
		payload = payload[frameLen:]
		frame++
	}
	return nil
}

var adtsRates = [16]uint32{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// MP4 box helpers. Whole frame data is written as it is demuxed; only track
// sample indexes / moov are buffered in memory.
func be16(v uint16) []byte        { var a [2]byte; binary.BigEndian.PutUint16(a[:], v); return a[:] }
func be32(v uint32) []byte        { var a [4]byte; binary.BigEndian.PutUint32(a[:], v); return a[:] }
func be64(v uint64) []byte        { var a [8]byte; binary.BigEndian.PutUint64(a[:], v); return a[:] }
func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func mp4box(typ string, parts ...[]byte) []byte {
	body := join(parts...)
	if len(body)+8 > 0xffffffff {
		panic("MP4 metadata box too large")
	}
	return join(be32(uint32(8+len(body))), []byte(typ), body)
}
func fullBox(typ string, version byte, flags uint32, data ...[]byte) []byte {
	return mp4box(typ, append([]byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}, join(data...)...))
}
func buildFtyp(container string) []byte {
	if container == "mov" {
		return mp4box("ftyp", []byte("qt  "), be32(0), []byte("qt  "))
	}
	return mp4box("ftyp", []byte("isom"), be32(512), []byte("isomiso2avc1mp41"))
}

var mp4Matrix = join(be32(0x10000), be32(0), be32(0), be32(0), be32(0x10000), be32(0), be32(0), be32(0), be32(0x40000000))

func buildMoov(tracks []*mediaTrack) ([]byte, error) {
	first := int64(1 << 62)
	for _, t := range tracks {
		if len(t.samples) == 0 {
			continue
		}
		dts90 := t.samples[0].dts * 90_000 / int64(t.timescale)
		if dts90 < first {
			first = dts90
		}
	}
	var traks [][]byte
	var longest uint64
	for _, t := range tracks {
		start := t.samples[0].dts * 90_000 / int64(t.timescale)
		delayMs := uint64(0)
		if start > first {
			// AAC and H.264 clocks normally share the same HLS timebase.
			// A multi-hour gap between their first DTS values is a reset, not
			// a legitimate delay: do not write a movie with hours of silence
			// and an apparently frozen picture.
			if start-first > 10*90_000 {
				return nil, fmt.Errorf("разные начальные PTS/DTS дорожек: %.1f сек; нужен независимый демультиплексор", float64(start-first)/90_000)
			}
			delayMs = uint64((start - first) * 1000 / 90_000)
		}
		trak, duration, err := buildTrak(t, delayMs)
		if err != nil {
			return nil, err
		}
		traks = append(traks, trak)
		if duration > longest {
			longest = duration
		}
	}
	var mvhd []byte
	if longest <= 0xffffffff {
		mvhd = fullBox("mvhd", 0, 0, be32(0), be32(0), be32(1000), be32(uint32(longest)), be32(0x10000), be16(0x0100), make([]byte, 10), mp4Matrix, make([]byte, 24), be32(uint32(len(traks)+1)))
	} else {
		mvhd = fullBox("mvhd", 1, 0, be64(0), be64(0), be32(1000), be64(longest), be32(0x10000), be16(0x0100), make([]byte, 10), mp4Matrix, make([]byte, 24), be32(uint32(len(traks)+1)))
	}
	parts := append([][]byte{mvhd}, traks...)
	return mp4box("moov", parts...), nil
}

func sampleDurations(t *mediaTrack) ([]uint32, uint64, error) {
	samples := t.samples
	durations := make([]uint32, len(samples))
	for i := 0; i+1 < len(samples); i++ {
		delta := samples[i+1].dts - samples[i].dts
		if delta < 1 || delta > int64(^uint32(0)) {
			return nil, 0, fmt.Errorf("некорректная DTS разница (%d) в треке %d samples %d/%d: before %d after %d", delta, t.id, i, len(samples), samples[i].dts, samples[i+1].dts)
		}
		durations[i] = uint32(delta)
	}
	if t.video {
		last := uint32(3000)
		if len(samples) > 1 {
			last = durations[len(samples)-2]
		}
		durations[len(samples)-1] = last
	} else {
		durations[len(samples)-1] = 1024
	}
	var sum uint64
	for _, duration := range durations {
		sum += uint64(duration)
	}
	return durations, sum, nil
}

func sampleStts(durations []uint32) []byte {
	var out bytes.Buffer
	if len(durations) == 0 {
		return fullBox("stts", 0, 0, be32(0))
	}
	var runs [][2]uint32
	for _, delta := range durations {
		if len(runs) == 0 || runs[len(runs)-1][1] != delta {
			runs = append(runs, [2]uint32{1, delta})
		} else {
			runs[len(runs)-1][0]++
		}
	}
	out.Write(be32(uint32(len(runs))))
	for _, entry := range runs {
		out.Write(be32(entry[0]))
		out.Write(be32(entry[1]))
	}
	return fullBox("stts", 0, 0, out.Bytes())
}

func sampleCtts(samples []mediaSample) []byte {
	var runs [][2]int64
	negative, nonzero := false, false
	for _, sample := range samples {
		offset := sample.pts - sample.dts
		if offset < 0 {
			negative = true
		}
		if offset != 0 {
			nonzero = true
		}
		if len(runs) == 0 || runs[len(runs)-1][1] != offset {
			runs = append(runs, [2]int64{1, offset})
		} else {
			runs[len(runs)-1][0]++
		}
	}
	if !nonzero {
		return nil
	}
	var out bytes.Buffer
	out.Write(be32(uint32(len(runs))))
	for _, run := range runs {
		out.Write(be32(uint32(run[0])))
		out.Write(be32(uint32(int32(run[1]))))
	}
	version := byte(0)
	if negative {
		version = 1
	}
	return fullBox("ctts", version, 0, out.Bytes())
}

func mp4Descriptor(tag byte, contents []byte) []byte {
	// MPEG-4 systems descriptors use a 7-bit variable length integer.
	n := len(contents)
	enc := []byte{byte(n & 0x7f)}
	for n >>= 7; n != 0; n >>= 7 {
		enc = append([]byte{byte(n&0x7f) | 0x80}, enc...)
	}
	return join([]byte{tag}, enc, contents)
}
func avcSampleEntry(t *mediaTrack) []byte {
	avcC := mp4box("avcC", []byte{1, t.sps[1], t.sps[2], t.sps[3], 0xff, 0xe1}, be16(uint16(len(t.sps))), t.sps, []byte{1}, be16(uint16(len(t.pps))), t.pps)
	entry := join(make([]byte, 6), be16(1), make([]byte, 16), be16(t.width), be16(t.height), be32(0x480000), be32(0x480000), be32(0), be16(1), make([]byte, 32), be16(0x18), be16(0xffff), avcC)
	return mp4box("avc1", entry)
}
func aacSampleEntry(t *mediaTrack) []byte {
	decSpecific := mp4Descriptor(0x05, t.asc[:])
	decConfig := mp4Descriptor(0x04, join([]byte{0x40, 0x15}, []byte{0, 0, 0}, be32(0), be32(0), decSpecific))
	ES := mp4Descriptor(0x03, join(be16(2), []byte{0}, decConfig, mp4Descriptor(0x06, []byte{2})))
	esds := fullBox("esds", 0, 0, ES)
	entry := join(make([]byte, 6), be16(1), make([]byte, 8), be16(uint16(t.channel)), be16(16), be16(0), be16(0), be32(t.timescale<<16), esds)
	return mp4box("mp4a", entry)
}

func buildTrak(t *mediaTrack, delayMs uint64) ([]byte, uint64, error) {
	durations, trackDuration, err := sampleDurations(t)
	if err != nil {
		return nil, 0, err
	}
	if t.video {
		// Decode duration (STTS) can end before the last presented B-frame:
		// retain the presentation tail in the track/edit duration.
		first := t.samples[0].dts
		for i, sample := range t.samples {
			end := sample.pts - first + int64(durations[i])
			if end > 0 && uint64(end) > trackDuration {
				trackDuration = uint64(end)
			}
		}
	}
	movieDuration := (trackDuration*1000+uint64(t.timescale)/2)/uint64(t.timescale) + delayMs

	var entry []byte
	if t.video {
		if len(t.sps) < 4 || len(t.pps) == 0 {
			return nil, 0, errors.New("не удалось получить SPS/PPS")
		}
		entry = avcSampleEntry(t)
	} else {
		entry = aacSampleEntry(t)
	}
	stsd := fullBox("stsd", 0, 0, be32(1), entry)
	stts := sampleStts(durations)
	stblContents := [][]byte{stsd, stts}
	if t.video {
		if ctts := sampleCtts(t.samples); ctts != nil {
			stblContents = append(stblContents, ctts)
		}
	}
	stblContents = append(stblContents, fullBox("stsc", 0, 0, be32(1), be32(1), be32(1), be32(1)))
	stsz := bytes.NewBuffer(make([]byte, 0, 12+4*len(t.samples)))
	stsz.Write(be32(0))
	stsz.Write(be32(uint32(len(t.samples))))
	co64 := bytes.NewBuffer(make([]byte, 0, 4+8*len(t.samples)))
	co64.Write(be32(uint32(len(t.samples))))
	stss := bytes.NewBuffer(make([]byte, 0, 4+4*len(t.samples)/10))
	keyCount := uint32(0)
	stss.Write(be32(0)) // patched below
	for i, sample := range t.samples {
		stsz.Write(be32(sample.size))
		co64.Write(be64(sample.offset))
		if t.video && sample.key {
			stss.Write(be32(uint32(i + 1)))
			keyCount++
		}
	}
	stblContents = append(stblContents, fullBox("stsz", 0, 0, stsz.Bytes()))
	if t.video && keyCount > 0 {
		binary.BigEndian.PutUint32(stss.Bytes()[:4], keyCount)
		stblContents = append(stblContents, fullBox("stss", 0, 0, stss.Bytes()))
	}
	stblContents = append(stblContents, fullBox("co64", 0, 0, co64.Bytes()))
	stbl := mp4box("stbl", stblContents...)
	dref := fullBox("dref", 0, 0, be32(1), fullBox("url ", 0, 1))
	dinf := mp4box("dinf", dref)
	var mediaHeader []byte
	if t.video {
		mediaHeader = fullBox("vmhd", 0, 1, make([]byte, 8))
	} else {
		mediaHeader = fullBox("smhd", 0, 0, make([]byte, 4))
	}
	minf := mp4box("minf", mediaHeader, dinf, stbl)
	var mdhd []byte
	if trackDuration <= 0xffffffff {
		mdhd = fullBox("mdhd", 0, 0, be32(0), be32(0), be32(t.timescale), be32(uint32(trackDuration)), be16(0x55c4), be16(0))
	} else {
		mdhd = fullBox("mdhd", 1, 0, be64(0), be64(0), be32(t.timescale), be64(trackDuration), be16(0x55c4), be16(0))
	}
	handler := "vide"
	name := "VideoHandler\x00"
	if !t.video {
		handler = "soun"
		name = "SoundHandler\x00"
	}
	hdlr := fullBox("hdlr", 0, 0, be32(0), []byte(handler), make([]byte, 12), []byte(name))
	mdia := mp4box("mdia", mdhd, hdlr, minf)
	volume, width, height := uint16(0), uint32(t.width)<<16, uint32(t.height)<<16
	if !t.video {
		volume, width, height = 0x100, 0, 0
	}
	var tkhd []byte
	if movieDuration <= 0xffffffff {
		tkhd = fullBox("tkhd", 0, 7, be32(0), be32(0), be32(t.id), be32(0), be32(uint32(movieDuration)), make([]byte, 8), be16(0), be16(0), be16(volume), be16(0), mp4Matrix, be32(width), be32(height))
	} else {
		tkhd = fullBox("tkhd", 1, 7, be64(0), be64(0), be32(t.id), be32(0), be64(movieDuration), make([]byte, 8), be16(0), be16(0), be16(volume), be16(0), mp4Matrix, be32(width), be32(height))
	}
	// An empty edit offsets tracks that start later (typical HLS A/V starts differ).
	elst := bytes.Buffer{}
	version := byte(0)
	if movieDuration > 0xffffffff {
		version = 1
	}
	if delayMs > 0 {
		elst.Write(be32(2))
		if version == 0 {
			elst.Write(be32(uint32(delayMs)))
			elst.Write(be32(0xffffffff))
		} else {
			elst.Write(be64(delayMs))
			elst.Write(be64(^uint64(0)))
		}
		elst.Write(be16(1))
		elst.Write(be16(0))
	} else {
		elst.Write(be32(1))
	}
	if version == 0 {
		elst.Write(be32(uint32(movieDuration - delayMs)))
		elst.Write(be32(0))
	} else {
		elst.Write(be64(movieDuration - delayMs))
		elst.Write(be64(0))
	}
	elst.Write(be16(1))
	elst.Write(be16(0))
	return mp4box("trak", tkhd, mp4box("edts", fullBox("elst", version, 0, elst.Bytes())), mdia), movieDuration, nil
}

// SPS contains coded size, which is required by QuickTime/MP4 avc1 headers.
type bitReader struct {
	data []byte
	pos  int
}

func (b *bitReader) bit() (uint, error) {
	if b.pos >= len(b.data)*8 {
		return 0, io.ErrUnexpectedEOF
	}
	x := uint((b.data[b.pos/8] >> uint(7-b.pos%8)) & 1)
	b.pos++
	return x, nil
}
func (b *bitReader) bits(n uint) (uint, error) {
	if n > 32 {
		return 0, errors.New("SPS bit count")
	}
	var v uint
	for i := uint(0); i < n; i++ {
		bit, err := b.bit()
		if err != nil {
			return 0, err
		}
		v = (v << 1) | bit
	}
	return v, nil
}
func (b *bitReader) ue() (uint, error) {
	var n uint
	for {
		bit, err := b.bit()
		if err != nil {
			return 0, err
		}
		if bit == 1 {
			break
		}
		n++
		if n > 30 {
			return 0, errors.New("SPS exp-golomb too large")
		}
	}
	rest, err := b.bits(n)
	return (uint(1) << n) - 1 + rest, err
}
func (b *bitReader) se() (int, error) {
	x, err := b.ue()
	if err != nil {
		return 0, err
	}
	if x&1 == 1 {
		return int((x + 1) / 2), nil
	}
	return -int(x / 2), nil
}
func (b *bitReader) scalingList(size int) error {
	last, next := 8, 8
	for i := 0; i < size; i++ {
		if next != 0 {
			delta, err := b.se()
			if err != nil {
				return err
			}
			next = (last + delta + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
	return nil
}
func parseAVCSize(sps []byte) (uint16, uint16, error) {
	if len(sps) < 5 || sps[0]&0x1f != 7 {
		return 0, 0, errors.New("неверный H.264 SPS")
	}
	rbsp := make([]byte, 0, len(sps))
	for i := 1; i < len(sps); i++ {
		if i >= 3 && sps[i] == 3 && sps[i-1] == 0 && sps[i-2] == 0 {
			continue
		}
		rbsp = append(rbsp, sps[i])
	}
	b := &bitReader{data: rbsp}
	profile, err := b.bits(8)
	if err != nil {
		return 0, 0, err
	}
	if _, err = b.bits(16); err != nil {
		return 0, 0, err
	}
	if _, err = b.ue(); err != nil {
		return 0, 0, err
	}
	chroma := uint(1)
	if profile == 100 || profile == 110 || profile == 122 || profile == 244 || profile == 44 || profile == 83 || profile == 86 || profile == 118 || profile == 128 || profile == 138 || profile == 144 {
		chroma, err = b.ue()
		if err != nil {
			return 0, 0, err
		}
		if chroma > 3 {
			return 0, 0, errors.New("неподдерживаемый SPS chroma_format_idc")
		}
		if chroma == 3 {
			if _, err = b.bit(); err != nil {
				return 0, 0, err
			}
		}
		if _, err = b.ue(); err != nil {
			return 0, 0, err
		}
		if _, err = b.ue(); err != nil {
			return 0, 0, err
		}
		if _, err = b.bit(); err != nil {
			return 0, 0, err
		}
		var scaling uint
		if scaling, err = b.bit(); err != nil {
			return 0, 0, err
		}
		if scaling != 0 {
			n := 8
			if chroma == 3 {
				n = 12
			}
			for i := 0; i < n; i++ {
				present, e := b.bit()
				if e != nil {
					return 0, 0, e
				}
				if present != 0 {
					size := 16
					if i >= 6 {
						size = 64
					}
					if e = b.scalingList(size); e != nil {
						return 0, 0, e
					}
				}
			}
		}
	}
	if _, err = b.ue(); err != nil {
		return 0, 0, err
	} // log2_max_frame_num_minus4
	poc, err := b.ue()
	if err != nil {
		return 0, 0, err
	}
	if poc == 0 {
		if _, err = b.ue(); err != nil {
			return 0, 0, err
		}
	} else if poc == 1 {
		if _, err = b.bit(); err != nil {
			return 0, 0, err
		}
		if _, err = b.se(); err != nil {
			return 0, 0, err
		}
		if _, err = b.se(); err != nil {
			return 0, 0, err
		}
		n, e := b.ue()
		if e != nil {
			return 0, 0, e
		}
		if n > 255 {
			return 0, 0, errors.New("SPS POC refs too many")
		}
		for i := uint(0); i < n; i++ {
			if _, err = b.se(); err != nil {
				return 0, 0, err
			}
		}
	}
	if _, err = b.ue(); err != nil {
		return 0, 0, err
	}
	if _, err = b.bit(); err != nil {
		return 0, 0, err
	}
	mbs, err := b.ue()
	if err != nil {
		return 0, 0, err
	}
	mbRows, err := b.ue()
	if err != nil {
		return 0, 0, err
	}
	frameOnly, err := b.bit()
	if err != nil {
		return 0, 0, err
	}
	if frameOnly == 0 {
		if _, err = b.bit(); err != nil {
			return 0, 0, err
		}
	}
	if _, err = b.bit(); err != nil {
		return 0, 0, err
	}
	cropped, err := b.bit()
	if err != nil {
		return 0, 0, err
	}
	var left, right, top, bottom uint
	if cropped != 0 {
		if left, err = b.ue(); err != nil {
			return 0, 0, err
		}
		if right, err = b.ue(); err != nil {
			return 0, 0, err
		}
		if top, err = b.ue(); err != nil {
			return 0, 0, err
		}
		if bottom, err = b.ue(); err != nil {
			return 0, 0, err
		}
	}
	width := int((mbs + 1) * 16)
	height := int((mbRows + 1) * 16 * (2 - frameOnly))
	cropX, cropY := 1, int(2-frameOnly)
	if chroma == 1 {
		cropX, cropY = 2, 2*int(2-frameOnly)
	} else if chroma == 2 {
		cropX, cropY = 2, int(2-frameOnly)
	}
	width -= int(left+right) * cropX
	height -= int(top+bottom) * cropY
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 {
		return 0, 0, errors.New("неверный H.264 размер кадра")
	}
	return uint16(width), uint16(height), nil
}

func outputPathFor(tsPath, container string) string {
	base := strings.TrimSuffix(tsPath, ".ts")
	return base + "." + container
}
