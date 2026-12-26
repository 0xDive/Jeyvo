package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

type archiveWindow struct {
	segments    []Segment
	skip        float64
	matchFrames bool
}

// Without HLS program dates, createdAt only narrows the search. Verify both
// neighbouring keyframes in the archive before trusting its media clock.
func gapWindow(p Playlist, started time.Time, g fillGap) (archiveWindow, error) {
	var w archiveWindow
	if len(p.Segments) == 0 {
		return w, errors.New("пустой архив")
	}
	w.matchFrames = p.Segments[0].ProgramDate.IsZero()
	start, end := g.start, g.end
	if w.matchFrames {
		if started.IsZero() {
			return w, errors.New("архив без временных меток")
		}
		start = start.Add(-15 * time.Second)
		end = end.Add(15 * time.Second)
	}
	at := started
	var prevEnd time.Time
	for _, s := range p.Segments {
		if !s.ProgramDate.IsZero() {
			at = s.ProgramDate
		}
		if at.IsZero() || s.Duration <= 0 || s.Duration > 120 || math.IsNaN(s.Duration) {
			return w, errors.New("некорректное время сегмента архива")
		}
		next := at.Add(time.Duration(s.Duration * 1e9))
		if next.After(start) && at.Before(end) {
			if s.Map != nil || s.TwitchAd || s.Discontinuity && len(w.segments) > 0 || !prevEnd.IsZero() && at.Sub(prevEnd).Abs() > 100*time.Millisecond {
				return w, errors.New("разрыв, реклама или неподдерживаемый контейнер внутри участка VOD")
			}
			if len(w.segments) == 0 {
				w.skip = g.start.Sub(at).Seconds()
			}
			w.segments = append(w.segments, s)
			prevEnd = next
		}
		at = next
	}
	if len(w.segments) == 0 || len(w.segments) > 1000 || w.skip < -0.05 || prevEnd.Before(g.end.Add(-50*time.Millisecond)) {
		return w, errors.New("VOD не покрывает пропуск")
	}
	return w, nil
}

type videoKey struct {
	time float64
	hash string
}

func videoKeys(ctx context.Context, path string) ([]videoKey, error) {
	binary, err := locateFFmpeg()
	if err != nil {
		return nil, err
	}
	probe, err := locateFFprobeForMux(binary)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	raw, err := backgroundCommandContext(ctx, probe, "-v", "error", "-select_streams", "v:0", "-show_packets", "-show_entries", "packet=pts_time,flags,data_hash", "-show_data_hash", "sha256", "-of", "json", path).Output()
	if err != nil {
		return nil, err
	}
	var obj struct {
		Packets []struct {
			PTS   string `json:"pts_time"`
			Flags string
			Hash  string `json:"data_hash"`
		}
	}
	if err = json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	var keys []videoKey
	for _, pkt := range obj.Packets {
		if strings.Contains(pkt.Flags, "K") && pkt.Hash != "" {
			if t, e := strconv.ParseFloat(pkt.PTS, 64); e == nil {
				keys = append(keys, videoKey{t, pkt.Hash})
			}
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("нет опорных кадров")
	}
	return keys, nil
}

func alignGap(ctx context.Context, files []*os.File, g fillGap, path string) (float64, error) {
	keys, err := videoKeys(ctx, path)
	if err != nil {
		return 0, err
	}
	var hashes []string
	for _, e := range []captureTimelineSegment{g.before, g.after} {
		local := path + ".ref.ts"
		if err := writeVODRange(ctx, files[e.Part-1], e.ByteOffset, e.ByteOffset+e.ByteLength, local); err != nil {
			return 0, err
		}
		ref, err := videoKeys(ctx, local)
		_ = os.Remove(local)
		if err != nil {
			return 0, err
		}
		hashes = append(hashes, ref[0].hash)
	}
	matches := 0
	var skip float64
	for _, a := range keys {
		if a.hash != hashes[0] {
			continue
		}
		for _, b := range keys {
			if b.hash == hashes[1] && math.Abs(b.time-a.time-g.before.Duration-g.seconds()) < .12 {
				matches++
				skip = b.time - keys[0].time - g.seconds()
			}
		}
	}
	if matches != 1 || skip < 0 {
		return 0, errors.New("соседние кадры VOD не совпали с эфиром или неоднозначны")
	}
	return skip, nil
}

func fetchGap(ctx context.Context, c *http.Client, id vodIdentity, vod nativeVODSource, p Playlist, g fillGap, files []*os.File, dir string, index int, s Settings) (string, error) {
	w, err := gapWindow(p, vod.Started, g)
	if err != nil {
		return "", err
	}
	raw := filepath.Join(dir, fmt.Sprintf("archive-%d.ts", index))
	f, err := os.OpenFile(raw, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var secs float64
	for _, seg := range w.segments {
		if err := requireDiskSpace(dir, s.MinFreeGB, availableDiskSpace); err != nil {
			return "", err
		}
		if err = validateNativeMediaURL(seg.URL); err != nil {
			return "", err
		}
		if seg.Key.URI != "" {
			if err = validateNativeMediaURL(seg.Key.URI); err != nil {
				return "", err
			}
		}
		data, e := getSegmentWithRetry(ctx, c, seg, id.URL, nil)
		if e == nil {
			data, e = decryptSegment(ctx, c, seg, id.URL, data)
		}
		if e != nil || validateTransportSegment(data) != nil {
			return "", errors.New("сегмент VOD недоступен или повреждён")
		}
		if err = writeAll(f, data); err != nil {
			return "", err
		}
		secs += seg.Duration
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	if w.matchFrames {
		w.skip, err = alignGap(ctx, files, g, raw)
		if err != nil {
			return "", err
		}
	}
	patch := raw
	if w.skip > .025 || math.Abs(secs-g.seconds()) > .05 {
		patch = raw + ".trim.ts"
		binary, err := locateFFmpeg()
		if err != nil {
			return "", err
		}
		cmd := backgroundCommandContext(ctx, binary, "-nostdin", "-v", "warning", "-progress", "pipe:1", "-nostats", "-ss", fmt.Sprintf("%.6f", max(0, w.skip)), "-i", raw, "-t", fmt.Sprintf("%.6f", g.seconds()), "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-f", "mpegts", "-n", patch)
		stderr, e := runFFmpeg(ctx, cmd)
		if e != nil || fatalCopyMuxWarning(stderr) != "" {
			return "", errors.New("не удалось выделить участок VOD без потери кадров")
		}
		_ = os.Remove(raw)
	}
	vr, err := mediaverify.Verify(ctx, patch, 0)
	if err != nil || vr.Status != "verified" || math.Abs(vr.DurationSeconds-g.seconds()) > .25 {
		return "", errors.New("длительность вставки не совпадает с пропуском")
	}
	return patch, nil
}
