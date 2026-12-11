package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// The optional DVR index must survive a recorder restart too. The TS remains
// authoritative: if the application crashed after fsync of a segment but
// before its index line, resume from the checkpoint's media duration without
// inventing any missing timeline rows.
func resumeCaptureTimelineWriter(rec Record, cp segmentCheckpoint) (*captureTimelineWriter, error) {
	path := captureTimelinePath(rec)
	if path == "" {
		return nil, errors.New("invalid capture timeline path")
	}
	mediaDuration := cp.Duration
	for _, part := range rec.Files[:len(rec.Files)-1] {
		mediaDuration += part.Duration
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		w, createErr := newCaptureTimelineWriter(rec)
		if createErr == nil {
			w.mediaSeconds = mediaDuration
		}
		return w, createErr
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > captureTimelineMaxBytes {
		return nil, errors.New("unsafe capture timeline")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	closeWith := func(err error) (*captureTimelineWriter, error) { _ = f.Close(); return nil, err }
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		return closeWith(errors.New("capture timeline changed during open"))
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil {
		return closeWith(err)
	}
	complete := bytes.LastIndexByte(data, '\n') + 1
	if complete == 0 && len(data) > 0 {
		return closeWith(errors.New("capture timeline has no confirmed rows"))
	}
	if complete > 0 {
		row := bytes.TrimSpace(data[:complete])
		if i := bytes.LastIndexByte(row, '\n'); i >= 0 {
			row = row[i+1:]
		}
		var last captureTimelineSegment
		if err := json.Unmarshal(row, &last); err != nil || !validTimelineSegment(last) || last.Part > len(rec.Files) || last.MediaStart+last.Duration > mediaDuration+0.25 {
			return closeWith(errors.New("invalid last committed capture timeline row"))
		}
	}
	if complete < len(data) {
		// A partial line is not a committed segment index. It is safe to
		// discard that trailing JSONL suffix, never video bytes.
		if err := f.Truncate(int64(complete)); err != nil {
			return closeWith(err)
		}
		if err := f.Sync(); err != nil {
			return closeWith(err)
		}
	}
	if _, err := f.Seek(int64(complete), io.SeekStart); err != nil {
		return closeWith(err)
	}
	return &captureTimelineWriter{file: f, mediaSeconds: mediaDuration}, nil
}
