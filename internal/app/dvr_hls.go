package app

// Zero-copy rolling DVR. Every playlist segment corresponds to a complete,
// fsync'ed piece of the ORIGINAL recording, with byte boundaries written only
// after saveSegmentCheckpoint succeeded. No other process reads beyond these
// boundaries; FFmpeg never touches the live source for HLS playback.
//
// Older captures do not have byte locations. They deliberately use the legacy
// MP4 snapshot path; guessing TS byte boundaries would expose half-written
// transport packets and create broken media playlists.
import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

const (
	liveDVRWindowSeconds       = 1200.0
	liveDVRMaxPlaylistSegments = 1600
	liveDVRMaxSegmentBytes     = 128 << 20
	liveDVRMaxInitBytes        = 16 << 20
)

var dvrRecordedPartName = regexp.MustCompile(`^part-[0-9]{4}\.(?:ts|mp4)(?:\.part)?$`)

type dvrHLSIndex struct {
	Rows                 []captureTimelineSegment
	PriorDiscontinuities int
	First                int           // absolute timeline row number (one-based, stable across reloads)
	Init                 map[int]int64 // part index -> length of committed fMP4 initialization box
	Live                 bool
}

func dvrHLSRows(rec Record) (dvrHLSIndex, error) {
	out := dvrHLSIndex{Init: map[int]int64{}, First: 1, Live: rec.Status == "recording"}
	if rec.SourceHasSeparateAudio {
		return out, errors.New("отдельные аудиодорожки требуют готового мультиплексированного MP4")
	}
	name := captureTimelinePath(rec)
	if name == "" {
		return out, errors.New("индекс HLS отсутствует")
	}
	before, err := os.Lstat(name)
	if err != nil {
		return out, err
	}
	if !before.Mode().IsRegular() || before.Size() > captureTimelineMaxBytes {
		return out, errors.New("небезопасный индекс DVR")
	}
	f, err := os.Open(name)
	if err != nil {
		return out, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return out, errors.New("индекс DVR изменён")
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, before.Size()), 16<<10)
	total := 0
	var last captureTimelineSegment
	seenParts := map[int]bool{}
	for {
		line, readErr := reader.ReadSlice('\n')
		if errors.Is(readErr, io.EOF) {
			break
		} // uncommitted partial tail
		if readErr != nil {
			return out, errors.New("слишком длинная или повреждённая строка DVR")
		}
		// bufio.Scanner may return an incomplete final JSONL line during an
		// append. Unlike a corrupted middle row, that is harmless.
		total++
		if total > captureTimelineMaxSegments {
			return out, errors.New("индекс DVR слишком большой")
		}
		var entry captureTimelineSegment
		if err := json.Unmarshal(line, &entry); err != nil {
			return out, errors.New("повреждена строка индекса DVR")
		}
		if !validTimelineSegment(entry) || entry.ByteLength <= 0 || entry.ByteLength > liveDVRMaxSegmentBytes || entry.ByteOffset < 0 ||
			entry.ByteOffset > math.MaxInt64-entry.ByteLength || (entry.Container != "ts" && entry.Container != "mp4") {
			return out, errors.New("неподдерживаемая или устаревшая карта сегментов")
		}
		if total > 1 && (entry.MediaStart < last.MediaStart+last.Duration-0.25 || entry.Part < last.Part || (entry.Part == last.Part && entry.ByteOffset < last.ByteOffset+last.ByteLength)) {
			return out, errors.New("сегменты DVR перекрываются")
		}
		if !seenParts[entry.Part] {
			seenParts[entry.Part] = true
			if entry.Container == "mp4" {
				if entry.ByteOffset <= 0 || entry.ByteOffset > liveDVRMaxInitBytes {
					return out, errors.New("некорректный fMP4 init")
				}
				out.Init[entry.Part] = entry.ByteOffset
			} else if entry.ByteOffset != 0 {
				return out, errors.New("сегмент TS начинается не с начала файла")
			}
		}
		// The disk checkpoint may precede the 5-second catalog refresh.
		// Temporarily hide the unadvertised tail of a new part; never hand a
		// player an index pointing at a file absent from the catalog.
		if entry.Part > len(rec.Files) {
			break
		}
		if _, err := dvrRecordedPart(rec, entry.Part, entry.Container); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, entry)
		// A 30-minute safety tail covers paused viewers and playlist reloads.
		// Never retain hours of old segments in an API handler's memory.
		if len(out.Rows) > liveDVRMaxPlaylistSegments+200 {
			if dvrDiscontinuity(out.Rows[0], out.Rows[1]) {
				out.PriorDiscontinuities++
			}
			out.Rows = out.Rows[1:]
			out.First++
		}
		last = entry
	}

	if len(out.Rows) == 0 {
		return out, errors.New("ожидаем первые записанные сегменты")
	}
	return out, nil
}

func dvrRecordedPart(rec Record, index int, container string) (string, error) {
	if index <= 0 || index > len(rec.Files) || rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) {
		return "", errors.New("часть DVR отсутствует в истории записи")
	}
	path := rec.Files[index-1].Path
	if !filepath.IsAbs(path) || filepath.Clean(filepath.Dir(path)) != filepath.Clean(workDirFor(rec.OutputStem)) || !dvrRecordedPartName.MatchString(filepath.Base(path)) {
		return "", errors.New("часть DVR имеет небезопасный путь")
	}
	suffix := "." + container
	if !strings.HasSuffix(path, suffix) && !strings.HasSuffix(path, suffix+".part") {
		return "", errors.New("контейнер сегмента не совпадает с записью")
	}
	return path, nil
}

func dvrHLSWindow(idx dvrHLSIndex) ([]captureTimelineSegment, int, float64, float64) {
	all := idx.Rows
	last := len(all) - 1
	edge := all[last].MediaStart + all[last].Duration
	start := last
	for start > 0 && last-start+1 < liveDVRMaxPlaylistSegments && edge-all[start-1].MediaStart <= liveDVRWindowSeconds {
		start--
	}
	end := all[last].MediaStart + all[last].Duration
	return all[start:], start, all[start].MediaStart, end
}

func dvrDiscontinuity(prev, next captureTimelineSegment) bool {
	return next.Discontinuity || next.Part != prev.Part || next.Container != prev.Container || next.Missing > 0 || next.FilteredAds > 0 || math.Abs(next.MediaStart-(prev.MediaStart+prev.Duration)) > .25
}

func dvrHLSManifest(id string, idx dvrHLSIndex) (string, float64, float64) {
	rows, start, begin, end := dvrHLSWindow(idx)
	sequence := start + idx.First
	discontinuities := idx.PriorDiscontinuities
	for i := 1; i <= start; i++ {
		if dvrDiscontinuity(idx.Rows[i-1], idx.Rows[i]) {
			discontinuities++
		}
	}
	target := 1
	for _, item := range rows {
		if v := int(math.Ceil(item.Duration)); v > target {
			target = v
		}
	}
	if target > 3600 {
		target = 3600
	}
	var out strings.Builder
	fmt.Fprintf(&out, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", target, sequence, discontinuities)
	// Sliding live playlist: MEDIA-SEQUENCE stays monotonic as the window moves.
	previousPart, previousContainer := -1, ""
	for i, item := range rows {
		if i > 0 && dvrDiscontinuity(rows[i-1], item) {
			out.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		if item.Container == "mp4" && (item.Part != previousPart || item.Container != previousContainer || i == 0) {
			fmt.Fprintf(&out, "#EXT-X-MAP:URI=\"/api/dvr/%s/hls/init/%d.mp4\"\n", id, item.Part)
		}
		if item.ProgramDate != nil {
			fmt.Fprintf(&out, "#EXT-X-PROGRAM-DATE-TIME:%s\n", item.ProgramDate.Format("2006-01-02T15:04:05.000Z07:00"))
		}
		fmt.Fprintf(&out, "#EXTINF:%.3f,\n/api/dvr/%s/hls/segment/%d.%s\n", item.Duration, id, sequence+i, item.Container)
		previousPart, previousContainer = item.Part, item.Container
	}
	if !idx.Live {
		out.WriteString("#EXT-X-ENDLIST\n")
	}
	return out.String(), begin, end
}

func dvrServeSection(w http.ResponseWriter, r *http.Request, path string, offset, length int64, contentType string) {
	if offset < 0 || length <= 0 || length > liveDVRMaxSegmentBytes || offset > math.MaxInt64-length {
		httpapi.WriteError(w, 404, "Сегмент DVR недоступен")
		return
	}
	// No symlink traversal: lstat and the opened handle must refer to the
	// same regular inode. SectionReader bounds even malicious Range requests.
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		httpapi.WriteError(w, 404, "Сегмент DVR недоступен")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		httpapi.WriteError(w, 404, "Сегмент DVR недоступен")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) || st.Size() < offset+length {
		httpapi.WriteError(w, 404, "Сегмент DVR ещё не записан")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), io.NewSectionReader(f, offset, length))
}

func (a *API) serveDVRHLS(w http.ResponseWriter, r *http.Request, rec Record, tail string) {
	idx, err := dvrHLSRows(rec)
	if err != nil {
		httpapi.WriteError(w, 409, "Непрерывный DVR для этой записи недоступен: "+shortError(err))
		return
	}
	if tail == "hls/index.m3u8" {
		manifest, _, _ := dvrHLSManifest(rec.ID, idx)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, manifest)
		}
		return
	}
	if strings.HasPrefix(tail, "hls/segment/") {
		name := strings.TrimPrefix(tail, "hls/segment/")
		seqString, typ, ok := strings.Cut(name, ".")
		seq, err := strconv.Atoi(seqString)
		if !ok || err != nil || seq < idx.First || seq-idx.First >= len(idx.Rows) || (typ != "ts" && typ != "mp4") {
			httpapi.WriteError(w, 404, "Сегмент DVR не найден")
			return
		}
		part := idx.Rows[seq-idx.First]
		if part.Container != typ {
			httpapi.WriteError(w, 404, "Неверный формат DVR")
			return
		}
		path, err := dvrRecordedPart(rec, part.Part, part.Container)
		if err != nil {
			httpapi.WriteError(w, 404, "Сегмент DVR не найден")
			return
		}
		mime := "video/mp2t"
		if typ == "mp4" {
			mime = "video/mp4"
		}
		dvrServeSection(w, r, path, part.ByteOffset, part.ByteLength, mime)
		return
	}
	if strings.HasPrefix(tail, "hls/init/") {
		name := strings.TrimPrefix(tail, "hls/init/")
		num, ext, ok := strings.Cut(name, ".")
		part, err := strconv.Atoi(num)
		initLength := idx.Init[part]
		if !ok || ext != "mp4" || err != nil || initLength <= 0 || initLength > liveDVRMaxInitBytes {
			httpapi.WriteError(w, 404, "Инициализация DVR не найдена")
			return
		}
		path, err := dvrRecordedPart(rec, part, "mp4")
		if err != nil {
			httpapi.WriteError(w, 404, "Инициализация DVR не найдена")
			return
		}
		dvrServeSection(w, r, path, 0, initLength, "video/mp4")
		return
	}
	httpapi.WriteError(w, 404, "DVR не найден")
}
