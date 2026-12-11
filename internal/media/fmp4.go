package media

// A small, bounded ISO-BMFF fragment joiner. Twitch and other CMAF HLS
// playlists typically use an initialization segment followed by moof/mdat
// pairs. A new HLS capture part begins with a fresh initialization segment;
// simply concatenating complete .mp4 files leaves multiple moov atoms and
// incompatible decode timestamps. This code retains just one init, verifies
// track compatibility, and rebases tfdt without touching compressed samples.
// Unsupported atom layouts are rejected rather than producing corrupt files.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
)

const maxFMP4Metadata = 16 << 20

type mp4Atom struct {
	kind        string
	start, size int64
	header      int64
}

func (b mp4Atom) end() int64 { return b.start + b.size }

func readMP4Atom(f *os.File, at, limit int64) (mp4Atom, error) {
	if at < 0 || at > limit || limit-at < 8 {
		return mp4Atom{}, errors.New("неполный заголовок MP4 atom")
	}
	var h [16]byte
	if _, err := f.ReadAt(h[:8], at); err != nil {
		return mp4Atom{}, err
	}
	size := int64(binary.BigEndian.Uint32(h[:4]))
	header := int64(8)
	switch size {
	case 0:
		size = limit - at
	case 1:
		if limit-at < 16 {
			return mp4Atom{}, errors.New("неполный extended MP4 atom")
		}
		if _, err := f.ReadAt(h[8:], at+8); err != nil {
			return mp4Atom{}, err
		}
		big := binary.BigEndian.Uint64(h[8:])
		if big > math.MaxInt64 {
			return mp4Atom{}, errors.New("слишком большой MP4 atom")
		}
		size, header = int64(big), 16
	}
	if size < header || size > limit-at {
		return mp4Atom{}, fmt.Errorf("неверная длина MP4 atom %q", h[4:8])
	}
	return mp4Atom{kind: string(h[4:8]), start: at, size: size, header: header}, nil
}

func readSmallAtom(f *os.File, box mp4Atom) ([]byte, error) {
	if box.size > maxFMP4Metadata {
		return nil, fmt.Errorf("MP4 atom %s превышает 16 МБ", box.kind)
	}
	b := make([]byte, int(box.size))
	_, err := f.ReadAt(b, box.start)
	return b, err
}

type memAtom struct {
	kind            string
	start, end, hdr int
}

func childAtoms(raw []byte, begin, end int) ([]memAtom, error) {
	if begin < 0 || begin > end || end > len(raw) {
		return nil, errors.New("неверные границы вложенного MP4 atom")
	}
	var result []memAtom
	for pos := begin; pos < end; {
		if end-pos < 8 {
			return nil, errors.New("обрезанный вложенный MP4 atom")
		}
		size := uint64(binary.BigEndian.Uint32(raw[pos:]))
		hdr := 8
		if size == 1 {
			if end-pos < 16 {
				return nil, errors.New("обрезанный 64-bit MP4 atom")
			}
			size = binary.BigEndian.Uint64(raw[pos+8:])
			hdr = 16
		} else if size == 0 {
			size = uint64(end - pos)
		}
		if size < uint64(hdr) || size > uint64(end-pos) {
			return nil, errors.New("повреждённая длина вложенного MP4 atom")
		}
		result = append(result, memAtom{kind: string(raw[pos+4 : pos+8]), start: pos, end: pos + int(size), hdr: hdr})
		pos += int(size)
	}
	return result, nil
}

func atomContent(b memAtom) int { return b.start + b.hdr }

func findChild(raw []byte, parent memAtom, kind string) (memAtom, error) {
	children, err := childAtoms(raw, atomContent(parent), parent.end)
	if err != nil {
		return memAtom{}, err
	}
	for _, child := range children {
		if child.kind == kind {
			return child, nil
		}
	}
	return memAtom{}, fmt.Errorf("отсутствует %s в %s", kind, parent.kind)
}

type fmp4Track struct {
	timescale  uint32
	defaultDur uint32
}

type fragmentInfo struct {
	id         uint32
	base       uint64
	duration   uint64
	tfdtOffset int
	tfdtSize   int
}

type fmp4Info struct {
	init      []byte
	tracks    map[uint32]fmp4Track
	first     map[uint32]uint64
	firstNano uint64
	fragments int
}

func readFMP4Init(raw []byte) (map[uint32]fmp4Track, error) {
	boxes, err := childAtoms(raw, 0, len(raw))
	if err != nil {
		return nil, err
	}
	tracks := map[uint32]fmp4Track{}
	for _, top := range boxes {
		if top.kind != "moov" {
			continue
		}
		children, err := childAtoms(raw, atomContent(top), top.end)
		if err != nil {
			return nil, err
		}
		var mvex memAtom
		for _, c := range children {
			if c.kind == "trak" {
				tk, err := findChild(raw, c, "tkhd")
				if err != nil {
					return nil, err
				}
				p := atomContent(tk)
				if p+24 > tk.end {
					return nil, errors.New("повреждён tkhd")
				}
				version := raw[p]
				idOffset := p + 12
				if version == 1 {
					idOffset = p + 20
				} else if version != 0 {
					return nil, errors.New("неподдерживаемая версия tkhd")
				}
				if idOffset+4 > tk.end {
					return nil, errors.New("обрезан идентификатор дорожки")
				}
				id := binary.BigEndian.Uint32(raw[idOffset:])
				mdia, err := findChild(raw, c, "mdia")
				if err != nil {
					return nil, err
				}
				mdhd, err := findChild(raw, mdia, "mdhd")
				if err != nil {
					return nil, err
				}
				p = atomContent(mdhd)
				scaleAt := p + 12
				if raw[p] == 1 {
					scaleAt = p + 20
				} else if raw[p] != 0 {
					return nil, errors.New("неподдерживаемая версия mdhd")
				}
				if scaleAt+4 > mdhd.end {
					return nil, errors.New("обрезан mdhd")
				}
				scale := binary.BigEndian.Uint32(raw[scaleAt:])
				if id == 0 || scale == 0 || tracks[id].timescale != 0 {
					return nil, errors.New("неверный track-id или timescale в fMP4")
				}
				tracks[id] = fmp4Track{timescale: scale}
			} else if c.kind == "mvex" {
				mvex = c
			}
		}
		if len(tracks) == 0 || mvex.kind == "" {
			return nil, errors.New("нет дорожек или mvex в fMP4")
		}
		defaults, err := childAtoms(raw, atomContent(mvex), mvex.end)
		if err != nil {
			return nil, err
		}
		for _, c := range defaults {
			if c.kind != "trex" {
				continue
			}
			p := atomContent(c)
			if p+24 > c.end {
				return nil, errors.New("обрезан trex")
			}
			id := binary.BigEndian.Uint32(raw[p+4:])
			track, ok := tracks[id]
			if !ok {
				return nil, errors.New("trex с неизвестным track-id")
			}
			track.defaultDur = binary.BigEndian.Uint32(raw[p+12:])
			tracks[id] = track
		}
		return tracks, nil
	}
	return nil, errors.New("отсутствует moov в fMP4")
}

func parseFragment(raw []byte, tracks map[uint32]fmp4Track) ([]fragmentInfo, int, error) {
	boxes, err := childAtoms(raw, 0, len(raw))
	if err != nil || len(boxes) != 1 || boxes[0].kind != "moof" {
		return nil, 0, errors.New("неверный moof")
	}
	children, err := childAtoms(raw, atomContent(boxes[0]), boxes[0].end)
	if err != nil {
		return nil, 0, err
	}
	seqAt := -1
	out := []fragmentInfo{}
	seenTracks := map[uint32]bool{}
	for _, child := range children {
		if child.kind == "mfhd" {
			p := atomContent(child)
			if p+8 > child.end {
				return nil, 0, errors.New("обрезан mfhd")
			}
			seqAt = p + 4
			continue
		}
		if child.kind != "traf" {
			continue
		}
		members, err := childAtoms(raw, atomContent(child), child.end)
		if err != nil {
			return nil, 0, err
		}
		id := uint32(0)
		defaultDur := uint32(0)
		var base uint64
		tfdtAt, tfdtSize := -1, 0
		truns := []memAtom{}
		for _, c := range members {
			p := atomContent(c)
			switch c.kind {
			case "tfhd":
				if p+8 > c.end {
					return nil, 0, errors.New("обрезан tfhd")
				}
				flags := binary.BigEndian.Uint32(raw[p:]) & 0xffffff
				// Absolute data offsets cannot survive relocation to a new file.
				if flags&1 != 0 {
					return nil, 0, errors.New("fMP4 использует абсолютные base_data_offset")
				}
				id = binary.BigEndian.Uint32(raw[p+4:])
				track, ok := tracks[id]
				if !ok {
					return nil, 0, fmt.Errorf("неизвестный fMP4 track-id %d", id)
				}
				defaultDur = track.defaultDur
				pos := p + 8
				if flags&2 != 0 {
					pos += 4
				}
				if flags&8 != 0 {
					if pos+4 > c.end {
						return nil, 0, errors.New("обрезан tfhd default duration")
					}
					defaultDur = binary.BigEndian.Uint32(raw[pos:])
					pos += 4
				}
				if flags&16 != 0 {
					pos += 4
				}
				if flags&32 != 0 {
					pos += 4
				}
				if pos > c.end {
					return nil, 0, errors.New("обрезан tfhd")
				}
			case "tfdt":
				if p+8 > c.end {
					return nil, 0, errors.New("обрезан tfdt")
				}
				tfdtAt, tfdtSize = p+4, 4
				if raw[p] == 1 {
					tfdtSize = 8
				} else if raw[p] != 0 {
					return nil, 0, errors.New("неподдерживаемая версия tfdt")
				}
				if tfdtAt+tfdtSize > c.end {
					return nil, 0, errors.New("обрезан tfdt base decode time")
				}
				if tfdtSize == 8 {
					base = binary.BigEndian.Uint64(raw[tfdtAt:])
				} else {
					base = uint64(binary.BigEndian.Uint32(raw[tfdtAt:]))
				}
			case "trun":
				truns = append(truns, c)
			case "senc", "saio", "saiz":
				return nil, 0, errors.New("зашифрованные или внешние сэмплы fMP4 не поддерживаются")
			}
		}
		if id == 0 || tfdtAt < 0 || len(truns) == 0 || seenTracks[id] {
			return nil, 0, errors.New("неполный или дублирующийся traf")
		}
		seenTracks[id] = true
		var duration uint64
		for _, trun := range truns {
			p := atomContent(trun)
			if p+8 > trun.end {
				return nil, 0, errors.New("обрезан trun")
			}
			flags := binary.BigEndian.Uint32(raw[p:]) & 0xffffff
			count := binary.BigEndian.Uint32(raw[p+4:])
			if count > 1_000_000 {
				return nil, 0, errors.New("слишком много сэмплов в trun")
			}
			pos := p + 8
			if flags&1 != 0 {
				pos += 4
			}
			if flags&4 != 0 {
				pos += 4
			}
			for i := uint32(0); i < count; i++ {
				dur := defaultDur
				if flags&0x100 != 0 {
					if pos+4 > trun.end {
						return nil, 0, errors.New("обрезан trun sample-duration")
					}
					dur = binary.BigEndian.Uint32(raw[pos:])
					pos += 4
				}
				if flags&0x200 != 0 {
					pos += 4
				}
				if flags&0x400 != 0 {
					pos += 4
				}
				if flags&0x800 != 0 {
					pos += 4
				}
				if pos > trun.end || dur == 0 || duration > math.MaxUint64-uint64(dur) {
					return nil, 0, errors.New("неверная длительность trun")
				}
				duration += uint64(dur)
			}
			if pos != trun.end {
				return nil, 0, errors.New("неожиданные данные в trun")
			}
		}
		if duration == 0 {
			return nil, 0, errors.New("пустой traf")
		}
		out = append(out, fragmentInfo{id: id, base: base, duration: duration, tfdtOffset: tfdtAt, tfdtSize: tfdtSize})
	}
	if seqAt < 0 || len(out) == 0 {
		return nil, 0, errors.New("moof без mfhd/traf")
	}
	return out, seqAt, nil
}

func ticksToNano(ticks uint64, scale uint32) (uint64, error) {
	if scale == 0 || ticks/uint64(scale) > math.MaxUint64/1_000_000_000 {
		return 0, errors.New("слишком большое время fMP4")
	}
	return (ticks/uint64(scale))*1_000_000_000 + (ticks%uint64(scale))*1_000_000_000/uint64(scale), nil
}
func nanoToTicks(nanos uint64, scale uint32) (uint64, error) {
	if nanos/1_000_000_000 > math.MaxUint64/uint64(scale) {
		return 0, errors.New("слишком длинная запись fMP4")
	}
	return (nanos/1_000_000_000)*uint64(scale) + ((nanos%1_000_000_000)*uint64(scale)+500_000_000)/1_000_000_000, nil
}

// walkFragmented opens each source twice (inspect first, copy later), avoiding
// allocations proportional to the size of a recording.
func inspectFMP4(path string) (fmp4Info, error) {
	return inspectFMP4Progress(path, nil)
}

func inspectFMP4Progress(path string, report func(int64)) (fmp4Info, error) {
	var out fmp4Info
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return out, err
	}
	var init []byte
	out.first = map[uint32]uint64{}
	var haveFTYP, haveMoov, awaitingMDAT bool
	for pos := int64(0); pos < stat.Size(); {
		box, err := readMP4Atom(f, pos, stat.Size())
		if err != nil {
			return out, err
		}
		switch box.kind {
		case "ftyp", "moov":
			if out.fragments > 0 || awaitingMDAT {
				return out, errors.New("внутри fMP4 обнаружен второй заголовок")
			}
			if box.kind == "ftyp" && haveFTYP || box.kind == "moov" && haveMoov {
				return out, errors.New("дублирующийся заголовок fMP4")
			}
			buf, err := readSmallAtom(f, box)
			if err != nil {
				return out, err
			}
			init = append(init, buf...)
			if box.kind == "ftyp" {
				haveFTYP = true
			} else {
				haveMoov = true
			}
		case "moof":
			if !haveFTYP || !haveMoov || awaitingMDAT {
				return out, errors.New("неожиданный moof без инициализации или mdat")
			}
			if out.tracks == nil {
				out.tracks, err = readFMP4Init(init)
				if err != nil {
					return out, err
				}
			}
			buf, err := readSmallAtom(f, box)
			if err != nil {
				return out, err
			}
			frags, _, err := parseFragment(buf, out.tracks)
			if err != nil {
				return out, err
			}
			for _, frag := range frags {
				if _, exists := out.first[frag.id]; !exists {
					out.first[frag.id] = frag.base
				}
			}
			awaitingMDAT = true
		case "mdat":
			if !awaitingMDAT {
				return out, errors.New("mdat без moof")
			}
			awaitingMDAT = false
			out.fragments++
		case "styp", "free", "skip", "emsg", "prft":
			// Auxiliary atoms may precede fragments or appear between moof/mdat.
		case "sidx", "mfra", "tfra", "mfro":
			if awaitingMDAT {
				return out, errors.New("индекс внутри moof/mdat не поддерживается")
			}
		default:
			return out, fmt.Errorf("неизвестный MP4 atom %s; исходные части сохранены", box.kind)
		}
		pos = box.end()
		if report != nil {
			report(pos)
		}
	}
	if !haveFTYP || !haveMoov || awaitingMDAT || out.fragments == 0 {
		return out, errors.New("неполная fMP4-запись")
	}
	out.init = init
	out.firstNano = math.MaxUint64
	for id, first := range out.first {
		ns, err := ticksToNano(first, out.tracks[id].timescale)
		if err != nil {
			return out, err
		}
		if ns < out.firstNano {
			out.firstNano = ns
		}
	}
	if out.firstNano == math.MaxUint64 {
		return out, errors.New("в fMP4 нет decode-time")
	}
	return out, nil
}

func JoinFragmentedMP4(sources []string, target string) (int64, error) {
	return JoinFragmentedMP4Context(context.Background(), sources, target)
}

func JoinFragmentedMP4Context(ctx context.Context, sources []string, target string) (int64, error) {
	return JoinFragmentedMP4ProgressContext(ctx, sources, target, nil)
}

// JoinFragmentedMP4ProgressContext accounts for both the metadata walk and
// the copy pass so the UI cannot appear frozen during large native joins.
func JoinFragmentedMP4ProgressContext(ctx context.Context, sources []string, target string, report ByteProgress) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(sources) == 0 {
		return 0, errors.New("нет fMP4 частей")
	}
	var totalBytes int64
	var sourceSizes []int64
	for _, src := range sources {
		st, err := os.Stat(src)
		if err != nil {
			return 0, err
		}
		if !st.Mode().IsRegular() {
			return 0, errors.New("исходный fMP4 не является обычным файлом")
		}
		totalBytes += st.Size()
		sourceSizes = append(sourceSizes, st.Size())
	}
	if report != nil {
		report(0, totalBytes*2)
	}
	var infos []fmp4Info
	var scanned int64
	var lastUpdate time.Time
	for i, src := range sources {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if filepath.Clean(src) == filepath.Clean(target) {
			return 0, errors.New("источник совпадает с итоговым файлом")
		}
		info, err := inspectFMP4Progress(src, func(pos int64) {
			if report != nil && time.Since(lastUpdate) >= 500*time.Millisecond {
				report(scanned+pos, totalBytes*2)
				lastUpdate = time.Now()
			}
		})
		if err != nil {
			return 0, fmt.Errorf("%s: %w", filepath.Base(src), err)
		}
		if len(infos) > 0 && !bytes.Equal(infos[0].init, info.init) {
			return 0, fmt.Errorf("%s: изменились параметры fMP4 дорожек; объединение небезопасно", filepath.Base(src))
		}
		infos = append(infos, info)
		scanned += sourceSizes[i]
	}
	if report != nil {
		report(totalBytes, totalBytes*2)
	}
	if _, err := os.Stat(target); err == nil {
		return 0, errors.New("итоговый файл уже существует")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0750); err != nil {
		return 0, err
	}
	temp := target + ".joining.part"
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
	if err != nil {
		return 0, err
	}
	defer os.Remove(temp)
	opened := true
	defer func() {
		if opened {
			_ = out.Close()
		}
	}()
	checkedOut := contextWriter{ctx, out}
	if _, err = checkedOut.Write(infos[0].init); err != nil {
		return 0, err
	}
	var anchorNS uint64 // end of the previous captured part, with ad gaps removed
	var sequence uint32
	var copied int64
	lastUpdate = time.Time{}
	for partIndex, path := range sources {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		info := infos[partIndex]
		input, err := os.Open(path)
		if err != nil {
			return 0, err
		}
		stat, err := input.Stat()
		if err != nil {
			input.Close()
			return 0, err
		}
		partEndNS := anchorNS
		for pos := int64(0); pos < stat.Size(); {
			if err := ctx.Err(); err != nil {
				input.Close()
				return 0, err
			}
			box, err := readMP4Atom(input, pos, stat.Size())
			if err != nil {
				input.Close()
				return 0, err
			}
			pos = box.end()
			if report != nil && time.Since(lastUpdate) >= 500*time.Millisecond {
				report(totalBytes+copied+pos, totalBytes*2)
				lastUpdate = time.Now()
			}
			if box.kind != "moof" {
				continue
			}
			moof, err := readSmallAtom(input, box)
			if err != nil {
				input.Close()
				return 0, err
			}
			frags, seqAt, err := parseFragment(moof, info.tracks)
			if err != nil {
				input.Close()
				return 0, err
			}
			sequence++
			binary.BigEndian.PutUint32(moof[seqAt:], sequence)
			for _, frag := range frags {
				origFirst := info.first[frag.id]
				if frag.base < origFirst {
					input.Close()
					return 0, errors.New("fMP4 decode time пошёл назад")
				}
				baseNS, err := ticksToNano(origFirst, info.tracks[frag.id].timescale)
				if err != nil {
					input.Close()
					return 0, err
				}
				if baseNS < info.firstNano || baseNS-info.firstNano > 30_000_000_000 {
					input.Close()
					return 0, errors.New("слишком большое рассогласование звука и видео fMP4")
				}
				startAt := anchorNS + baseNS - info.firstNano
				newFirst, err := nanoToTicks(startAt, info.tracks[frag.id].timescale)
				if err != nil {
					input.Close()
					return 0, err
				}
				if newFirst > math.MaxUint64-(frag.base-origFirst) {
					input.Close()
					return 0, errors.New("fMP4 decode timestamp overflow")
				}
				newBase := newFirst + frag.base - origFirst
				if frag.tfdtSize == 4 {
					if newBase > math.MaxUint32 {
						input.Close()
						return 0, errors.New("32-bit tfdt переполнен (слишком длинная запись)")
					}
					binary.BigEndian.PutUint32(moof[frag.tfdtOffset:], uint32(newBase))
				} else {
					binary.BigEndian.PutUint64(moof[frag.tfdtOffset:], newBase)
				}
				if newBase > math.MaxUint64-frag.duration {
					input.Close()
					return 0, errors.New("переполнение времени fMP4")
				}
				endNS, err := ticksToNano(newBase+frag.duration, info.tracks[frag.id].timescale)
				if err != nil {
					input.Close()
					return 0, err
				}
				if endNS > partEndNS {
					partEndNS = endNS
				}
			}
			if _, err = checkedOut.Write(moof); err != nil {
				input.Close()
				return 0, err
			}
			// Keep intermediate boxes unchanged: trun offsets stay relative to moof.
			foundMDAT := false
			for pos < stat.Size() {
				following, nextErr := readMP4Atom(input, pos, stat.Size())
				if nextErr != nil {
					input.Close()
					return 0, nextErr
				}
				if following.kind != "mdat" && following.kind != "free" && following.kind != "skip" && following.kind != "emsg" && following.kind != "prft" {
					input.Close()
					return 0, fmt.Errorf("неожиданный atom %s между moof и mdat", following.kind)
				}
				if _, err = input.Seek(pos, io.SeekStart); err == nil {
					_, err = io.CopyN(checkedOut, input, following.size)
				}
				if err != nil {
					input.Close()
					return 0, err
				}
				pos = following.end()
				if following.kind == "mdat" {
					foundMDAT = true
					break
				}
			}
			if !foundMDAT {
				input.Close()
				return 0, errors.New("отсутствует mdat после moof")
			}
		}
		if err = input.Close(); err != nil {
			return 0, err
		}
		copied += sourceSizes[partIndex]
		anchorNS = partEndNS
	}
	if err = out.Sync(); err != nil {
		return 0, err
	}
	if err = out.Close(); err != nil {
		return 0, err
	}
	opened = false
	st, err := os.Stat(temp)
	if err != nil {
		return 0, err
	}
	if st.Size() <= int64(len(infos[0].init)) {
		return 0, errors.New("пустой объединённый fMP4")
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err = os.Rename(temp, target); err != nil {
		return 0, err
	}
	if report != nil {
		report(totalBytes*2, totalBytes*2)
	}
	return st.Size(), nil
}
