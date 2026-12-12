package app

// The capture timeline is a deliberately separate, append-only index. Video
// samples are never altered to align chat: HLS program-date-time is authoritative
// only when supplied by the origin; skipped segment counts without a clock do
// not justify inventing a duration. Older recordings have no index.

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
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

const (
	captureTimelineMaxBytes    = 48 << 20
	captureTimelineMaxSegments = 250000
	captureTimelineMaxGaps     = 500
	captureTimelineMaxAnchors  = 4000
)

type captureTimelineSegment struct {
	Version       int        `json:"version"`
	MediaStart    float64    `json:"media_start_seconds"`
	Duration      float64    `json:"duration_seconds"`
	ProgramDate   *time.Time `json:"program_date,omitempty"`
	Sequence      uint64     `json:"sequence"`
	Part          int        `json:"part"`
	Missing       uint64     `json:"missing_segments,omitempty"`
	FilteredAds   int        `json:"filtered_ads,omitempty"`
	Discontinuity bool       `json:"discontinuity,omitempty"`
	// Optional in pre-4.52 indexes. Exactly describes the committed original
	// segment, allowing a DVR playlist without FFmpeg, copying or remuxing.
	ByteOffset int64  `json:"byte_offset,omitempty"`
	ByteLength int64  `json:"byte_length,omitempty"`
	Container  string `json:"container,omitempty"`
}

type captureTimelineGap struct {
	AtSeconds       float64 `json:"at_seconds"`
	Seconds         float64 `json:"seconds,omitempty"` // omitted if unknown
	Reason          string  `json:"reason"`
	MissingSegments uint64  `json:"missing_segments,omitempty"`
	FilteredAds     int     `json:"filtered_ads,omitempty"`
}

type captureTimelineAnchor struct {
	AtSeconds   float64 `json:"at_seconds"`
	ChatSeconds float64 `json:"chat_seconds"`
}

type captureTimelineResponse struct {
	Available       bool                    `json:"available"`
	AutoSync        bool                    `json:"auto_sync"`
	Coverage        float64                 `json:"program_date_coverage"`
	DurationSeconds float64                 `json:"duration_seconds"`
	Segments        int                     `json:"segments"`
	GapCount        int                     `json:"gap_count"`
	MissingSegments uint64                  `json:"missing_segments"`
	FilteredAds     int                     `json:"filtered_ads"`
	Gaps            []captureTimelineGap    `json:"gaps"`
	Anchors         []captureTimelineAnchor `json:"anchors"`
	Note            string                  `json:"note,omitempty"`
}

func captureTimelinePath(rec Record) string {
	if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) {
		return ""
	}
	return rec.OutputStem + ".capture-timeline.jsonl"
}

// Created once when the recording starts. O_EXCL avoids overwriting a
// previously captured timeline after a stem collision or interrupted recovery.
// Errors in this optional index must not abort video capture.
type captureTimelineWriter struct {
	file            *os.File
	mediaSeconds    float64
	filteredPending int
	errorReported   bool
	disabled        bool
	unsynced        int
}

func newCaptureTimelineWriter(rec Record) (*captureTimelineWriter, error) {
	path := captureTimelinePath(rec)
	if path == "" {
		return nil, errors.New("неверный путь карты HLS")
	}
	// Reject an existing directory entry even when it is a dangling link.
	if _, err := os.Lstat(path); err == nil {
		return nil, os.ErrExist
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &captureTimelineWriter{file: f}, nil
}

func (w *captureTimelineWriter) noteFilteredAd(Segment) {
	if w != nil && !w.disabled {
		w.filteredPending++
	}
}

// recordCommitted must be called only after the video bytes and recovery
// checkpoint have been committed successfully, never before a retry/rollback.
func (w *captureTimelineWriter) recordCommitted(seg Segment, part int, missing uint64) error {
	if w == nil || w.disabled || w.file == nil {
		return nil
	}
	if math.IsNaN(seg.Duration) || math.IsInf(seg.Duration, 0) || seg.Duration <= 0 || seg.Duration > 3600 {
		w.disabled = true
		return errors.New("неверная длительность HLS-сегмента")
	}
	event := captureTimelineSegment{
		Version: 1, MediaStart: w.mediaSeconds, Duration: seg.Duration,
		Sequence: seg.Sequence, Part: part, Missing: missing,
		FilteredAds: w.filteredPending, Discontinuity: seg.Discontinuity,
		ByteOffset: seg.savedByteOffset, ByteLength: seg.savedByteLength,
	}
	if seg.savedByteLength > 0 {
		if seg.Map != nil {
			event.Container = "mp4"
		} else {
			event.Container = "ts"
		}
	}
	if !seg.ProgramDate.IsZero() {
		date := seg.ProgramDate.UTC()
		event.ProgramDate = &date
	}
	serialized, err := json.Marshal(event)
	if err != nil {
		return err
	}
	serialized = append(serialized, '\n')
	if n, err := w.file.Write(serialized); err != nil || n != len(serialized) {
		w.disabled = true
		if err != nil {
			return err
		}
		return io.ErrShortWrite
	}
	w.mediaSeconds += seg.Duration
	w.filteredPending = 0
	w.unsynced++
	// The media file itself is sync'ed after every segment. This optional
	// index gets a bounded 30-segment (~1 minute) durability window without
	// doubling the synchronous write cost of capture.
	if w.unsynced >= 30 {
		if err := w.file.Sync(); err != nil {
			w.disabled = true
			return err
		}
		w.unsynced = 0
	}
	return nil
}

func (w *captureTimelineWriter) close() error {
	if w == nil || w.file == nil {
		return nil
	}
	err := w.file.Sync()
	if e := w.file.Close(); err == nil {
		err = e
	}
	w.file = nil
	return err
}

func validTimelineSegment(s captureTimelineSegment) bool {
	return s.Version == 1 && s.Part >= 1 && !math.IsNaN(s.MediaStart) && !math.IsInf(s.MediaStart, 0) && s.MediaStart >= 0 && s.MediaStart <= 7*24*3600 &&
		!math.IsNaN(s.Duration) && !math.IsInf(s.Duration, 0) && s.Duration > 0 && s.Duration <= 3600 &&
		s.Missing <= 1000000 && s.FilteredAds >= 0 && s.FilteredAds <= 20000
}

// readCaptureTimeline never tries to inspect or change the media file. It reads
// at most the bounded index, checks the original file identity, and rejects
// symlinks/non-regular files. A partial trailing JSONL line can occur while a
// capture is active, so it is ignored, not treated as missing video.
func readCaptureTimeline(rec Record) (captureTimelineResponse, error) {
	out := captureTimelineResponse{Gaps: []captureTimelineGap{}, Anchors: []captureTimelineAnchor{}}
	path := captureTimelinePath(rec)
	if path == "" {
		return out, errors.New("неверный путь карты HLS")
	}
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		out.Note = "Для старой записи карта HLS не сохранялась"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if !before.Mode().IsRegular() || before.Size() > captureTimelineMaxBytes {
		return out, errors.New("небезопасный или слишком большой индекс HLS")
	}
	file, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return out, errors.New("индекс HLS изменён при открытии")
	}
	// Read only bytes present at the start of this request. Avoid a growing
	// capture indefinitely extending the response.
	scanner := bufio.NewScanner(io.LimitReader(file, before.Size()))
	scanner.Buffer(make([]byte, 4096), 16<<10)
	var previous captureTimelineSegment
	var previousEnd time.Time
	var havePrevious bool
	var dated int
	var lastOffset float64
	var lastAnchor float64
	var untrustedClock bool
	var invalid bool
	for scanner.Scan() {
		if out.Segments >= captureTimelineMaxSegments {
			return out, errors.New("слишком много HLS-сегментов в индексе")
		}
		var entry captureTimelineSegment
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil || !validTimelineSegment(entry) {
			// A truncated last line is possible during active append, but a bad
			// middle line means automatic alignment cannot be trusted.
			invalid = true
			continue
		}
		if havePrevious && math.Abs(entry.MediaStart-(previous.MediaStart+previous.Duration)) > .25 {
			invalid = true // a hole in the committed index
		}
		out.Available = true
		out.Segments++
		out.DurationSeconds = entry.MediaStart + entry.Duration
		out.MissingSegments += entry.Missing
		out.FilteredAds += entry.FilteredAds
		var missingTime float64
		if entry.ProgramDate != nil {
			if !rec.StartedAt.IsZero() {
				chatSeconds := entry.ProgramDate.Sub(rec.StartedAt).Seconds()
				if chatSeconds >= -300 && chatSeconds <= 7*24*3600 {
					dated++
					offset := chatSeconds - entry.MediaStart
					// Preserve step changes rather than smoothing the missing
					// period: the first surviving frame after the gap maps to
					// the corresponding actual stream clock.
					if len(out.Anchors) == 0 || math.Abs(offset-lastOffset) >= .75 || entry.Discontinuity ||
						entry.Missing > 0 || entry.FilteredAds > 0 || entry.MediaStart-lastAnchor >= 120 {
						if len(out.Anchors) < captureTimelineMaxAnchors {
							out.Anchors = append(out.Anchors, captureTimelineAnchor{AtSeconds: entry.MediaStart, ChatSeconds: chatSeconds})
						} else {
							invalid = true
						}
						lastAnchor, lastOffset = entry.MediaStart, offset
					}
				} else {
					untrustedClock = true
				}
			}
			if havePrevious && !previousEnd.IsZero() {
				missingTime = entry.ProgramDate.Sub(previousEnd).Seconds()
				if missingTime < -2 {
					untrustedClock = true
				}
			}
		}
		isGap := havePrevious && (entry.Missing > 0 || entry.FilteredAds > 0 || entry.Discontinuity || missingTime > 1.5)
		if isGap {
			// Without dates on both sides of a gap there is no reliable
			// piecewise clock correction, even if nearby segments have PDT.
			if entry.ProgramDate == nil || previousEnd.IsZero() {
				untrustedClock = true
			}
			kind := "hls_clock_jump"
			switch {
			case entry.FilteredAds > 0:
				kind = "advertisement"
			case entry.Missing > 0:
				kind = "missing_segments"
			case entry.Discontinuity:
				kind = "discontinuity"
			}
			out.GapCount++
			if len(out.Gaps) < captureTimelineMaxGaps {
				gap := captureTimelineGap{AtSeconds: entry.MediaStart, Reason: kind, MissingSegments: entry.Missing, FilteredAds: entry.FilteredAds}
				if missingTime > 1.5 && missingTime < 3600*6 {
					gap.Seconds = math.Round(missingTime*10) / 10
				}
				out.Gaps = append(out.Gaps, gap)
			}
		}
		previous = entry
		havePrevious = true
		previousEnd = time.Time{}
		if entry.ProgramDate != nil {
			previousEnd = entry.ProgramDate.Add(time.Duration(entry.Duration * float64(time.Second)))
		}
	}
	if err := scanner.Err(); err != nil {
		return out, fmt.Errorf("чтение индекса HLS: %w", err)
	}
	if out.Segments > 0 {
		out.Coverage = math.Round(1000*float64(dated)/float64(out.Segments)) / 1000
	}
	out.AutoSync = out.Coverage >= .95 && len(out.Anchors) >= 1 && !invalid && !untrustedClock
	if !out.AutoSync && out.Available {
		out.Note = "Недостаточно достоверных меток EXT-X-PROGRAM-DATE-TIME для автоматической синхронизации; доступна ручная поправка"
	}
	if out.GapCount > len(out.Gaps) {
		out.Note += " Показаны не все разрывы."
	}
	return out, nil
}

func (a *API) recordingCaptureTimeline(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" || id == "." || id == ".." || len(id) > 200 {
		httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
		return
	}
	for _, rec := range a.store.read().Recordings {
		if rec.ID != id {
			continue
		}
		result, err := readCaptureTimeline(rec)
		if err != nil {
			// Do not leak configured recording paths in an HTTP error, including
			// over the remote authenticated interface.
			httpapi.WriteError(w, http.StatusConflict, "Карта HLS недоступна или повреждена")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, result)
		return
	}
	httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
}
