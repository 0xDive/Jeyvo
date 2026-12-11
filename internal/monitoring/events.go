package monitoring

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// MonitorEvent is deliberately a small, redactable event record. The journal
// stores no passwords, cookies, authorization headers, playlist query strings,
// or notification bodies. It is separate from state.json's legacy event list.
type MonitorEvent struct {
	At        time.Time         `json:"at"`
	Level     string            `json:"level"`
	Kind      string            `json:"kind"`
	ChannelID string            `json:"channel_id,omitempty"`
	RecordID  string            `json:"record_id,omitempty"`
	JobID     string            `json:"job_id,omitempty"`
	Code      string            `json:"code,omitempty"`
	Message   string            `json:"message"`
	Details   map[string]string `json:"details,omitempty"`
	// Presentation-only aggregation. Raw JSONL events stay unchanged.
	RepeatCount int        `json:"repeat_count,omitempty"`
	FirstAt     *time.Time `json:"first_at,omitempty"`
}

type MonitorEventFilter struct {
	Level, Kind, ChannelID, RecordID, JobID, Query string
	Since, Until                                   time.Time
	Offset, Limit                                  int
	CollapseEventSubRepeats                        bool
}

type MonitorEventPage struct {
	Events []MonitorEvent `json:"events"`
	Total  int            `json:"total"`
	Offset int            `json:"offset"`
	Limit  int            `json:"limit"`
}

var allowedJournalDetail = map[string]bool{
	"operation": true, "engine": true, "mode": true, "backend": true, "video_encoder": true, "video_codec": true,
	"audio_encoder": true, "hw_decode": true, "decode_format": true, "preset": true, "pixel_format": true,
	"crf": true, "cq": true, "qp": true, "video_quality": true, "video_bitrate": true, "audio_bitrate": true,
	"max_bitrate": true, "output_fps": true, "resolution": true, "threads": true, "fps_mode": true,
	"allow_software": true, "container": true, "input_format": true, "movflags": true, "loglevel": true,
	"inputs": true, "video_filters": true, "audio_filters": true, "elapsed_ms": true, "elapsed_seconds": true,
	"exit_code": true, "state": true, "pid": true, "frames": true, "fps": true, "speed": true,
	"bitrate": true, "output_bytes": true, "duplicate_frames": true, "dropped_frames": true,
	"out_time_us": true, "media_time": true, "progress_state": true, "total_seconds": true, "percent": true, "eta_seconds": true,
}

const EventRotateBytes = 2 << 20
const monitorEventBackups = 3

var (
	monitorURL            = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	monitorSensitiveParam = regexp.MustCompile(`(?i)(\b(?:token|access_token|refresh_token|auth|authorization|client_secret|password|key|sig|signature|code|cookie|session)\s*[:=]\s*)[^\s&;,]+`)
	monitorBearer         = regexp.MustCompile(`(?i)\b(bearer|oauth)\s+[A-Za-z0-9_.~+/-]{10,}`)
	monitorTelegram       = regexp.MustCompile(`\b\d{8,12}:[A-Za-z0-9_-]{30,}\b`)
)

func Redact(input string) string {
	s := RedactFull(input)
	r := []rune(s)
	if len(r) > 1600 {
		return string(r[:1600]) + "…"
	}
	return s
}

// Redact the complete FFmpeg output *before* splitting it into JSONL events:
// splitting a signed URL or bearer token first could expose a fragment in
// the next chunk that no longer matches the redaction pattern.
func RedactFull(input string) string {
	s := monitorURL.ReplaceAllStringFunc(input, func(raw string) string {
		// Keep only the origin. URL paths and queries can themselves embed
		// session tokens, especially with signed HLS/CDN URLs.
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return "[URL скрыт]"
		}
		// url.Parse gives us the hostname without userinfo. Reconstructing
		// the origin manually guarantees that user:pass@host is never logged.
		host := u.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		if port := u.Port(); port != "" {
			host += ":" + port
		}
		// Use a URL-safe, whitespace-free marker. The journal may redact
		// again on append, so this placeholder MUST be idempotent.
		return strings.ToLower(u.Scheme) + "://" + host + "/[путь_скрыт]"
	})
	s = monitorBearer.ReplaceAllString(s, "${1} [скрыто]")
	s = monitorSensitiveParam.ReplaceAllString(s, "${1}[скрыто]")
	s = monitorTelegram.ReplaceAllString(s, "[токен Telegram скрыт]")
	return s
}

func normalizedLevel(s string) string {
	switch strings.ToLower(s) {
	case "error", "warning", "info":
		return strings.ToLower(s)
	default:
		return "info"
	}
}

// EventJournal bounds disk usage with 3 backups, each up to 2 MiB.
// A concurrent read sees complete JSONL lines or safely skips a trailing one.
type EventJournal struct {
	mu   sync.Mutex
	path string
}

func NewEventJournal(dataDir string) *EventJournal {
	return &EventJournal{path: filepath.Join(dataDir, "diagnostics", "events.jsonl")}
}

func (j *EventJournal) Append(ev MonitorEvent) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	ev.Level = normalizedLevel(ev.Level)
	if ev.Kind == "" {
		ev.Kind = "general"
	}
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	ev.Message = Redact(ev.Message)
	ev.ChannelID = Redact(ev.ChannelID)
	ev.RecordID = Redact(ev.RecordID)
	ev.JobID = Redact(ev.JobID)
	ev.Code = Redact(ev.Code)
	// Structured media details are allowlisted and strictly bounded, just like
	// text events. No output paths, FFmpeg commands, URLs or token fragments.
	if len(ev.Details) > 0 {
		safe := make(map[string]string)
		for key, value := range ev.Details {
			if !allowedJournalDetail[key] {
				continue
			}
			if len(safe) >= 32 {
				break
			}
			value = Redact(value)
			if runes := []rune(value); len(runes) > 120 {
				value = string(runes[:120])
			}
			safe[key] = value
		}
		ev.Details = safe
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err = os.MkdirAll(filepath.Dir(j.path), 0700); err != nil {
		return err
	}
	if st, statErr := os.Stat(j.path); statErr == nil && st.Size()+int64(len(body)) > EventRotateBytes {
		if err = rotateMonitorFile(j.path, monitorEventBackups); err != nil {
			return err
		}
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	file, err := os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(body)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func rotateMonitorFile(path string, backups int) error {
	_ = os.Remove(fmt.Sprintf("%s.%d", path, backups))
	for i := backups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", path, i)
		dst := fmt.Sprintf("%s.%d", path, i+1)
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(path, path+".1"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (f MonitorEventFilter) matches(ev MonitorEvent) bool {
	if f.Level != "" && ev.Level != f.Level {
		return false
	}
	if f.Kind != "" && ev.Kind != f.Kind {
		return false
	}
	if f.ChannelID != "" && ev.ChannelID != f.ChannelID {
		return false
	}
	if f.RecordID != "" && ev.RecordID != f.RecordID {
		return false
	}
	if f.JobID != "" && ev.JobID != f.JobID {
		return false
	}
	if !f.Since.IsZero() && ev.At.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && ev.At.After(f.Until) {
		return false
	}
	if f.Query != "" {
		haystack := strings.ToLower(ev.Message + " " + ev.Code)
		for key, val := range ev.Details {
			haystack += " " + strings.ToLower(key+" "+val)
		}
		if !strings.Contains(haystack, strings.ToLower(f.Query)) {
			return false
		}
	}
	return true
}

func (j *EventJournal) List(filter MonitorEventFilter) (MonitorEventPage, error) {
	if filter.Limit <= 0 || filter.Limit > 50000 {
		filter.Limit = 100
	}
	if filter.Offset < 0 || filter.Offset > 100000 {
		return MonitorEventPage{}, errors.New("неверное смещение")
	}
	out := MonitorEventPage{Events: []MonitorEvent{}, Offset: filter.Offset, Limit: filter.Limit}
	if j == nil {
		return out, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	// Retain the requested newest slice, rather than allocating the whole log.
	capNeeded := filter.Offset + filter.Limit
	var recent []MonitorEvent
	for i := monitorEventBackups; i >= 0; i-- {
		path := j.path
		if i > 0 {
			path = fmt.Sprintf("%s.%d", j.path, i)
		}
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 4096), EventRotateBytes+4096)
		for scanner.Scan() {
			var ev MonitorEvent
			if json.Unmarshal(scanner.Bytes(), &ev) != nil {
				continue
			}
			if !filter.matches(ev) {
				continue
			}
			// Old versions emitted the same EventSub refresh failure every
			// 30 seconds, sometimes thousands of times. Fold only consecutive
			// identical warning events in the page view; never delete history
			// and never change the unfiltered JSONL export.
			if filter.CollapseEventSubRepeats && ev.Code == "eventsub_oauth_retry" && len(recent) > 0 {
				last := &recent[len(recent)-1]
				if last.Code == ev.Code && last.Level == ev.Level && last.Kind == ev.Kind && last.Message == ev.Message &&
					last.ChannelID == ev.ChannelID && last.RecordID == ev.RecordID &&
					!ev.At.Before(last.At) && ev.At.Sub(last.At) <= 15*time.Minute {
					if last.RepeatCount == 0 {
						last.RepeatCount = 1
						first := last.At
						last.FirstAt = &first
					}
					last.RepeatCount++
					last.At = ev.At
					continue
				}
			}
			out.Total++
			// Bound allocations even when a client asks for a huge offset.
			recent = append(recent, ev)
			if len(recent) > capNeeded {
				copy(recent, recent[1:])
				recent = recent[:capNeeded]
			}
		}
		err = scanner.Err()
		closeErr := file.Close()
		if err != nil {
			return out, err
		}
		if closeErr != nil {
			return out, closeErr
		}
	}
	// At this point 'recent' contains the last (offset+limit) matching entries.
	for i := len(recent) - 1 - filter.Offset; i >= 0 && len(out.Events) < filter.Limit; i-- {
		out.Events = append(out.Events, recent[i])
	}
	return out, nil
}

// ObservedBroadcast is a bounded interval witnessed by Twitch EventSub.
// It is not a statement that all Twitch streams were observed: missing either
// edge makes an interval unprovable, and those cases are ignored.
type ObservedBroadcast struct {
	ChannelID string
	Start     time.Time
	End       time.Time
}

// JournalAnalytics scans the bounded journal in O(events) time and keeps only
// detected Twitch intervals and a few incident counters in memory.
func (j *EventJournal) JournalAnalytics(since, until time.Time) (map[string]int, []ObservedBroadcast, bool, error) {
	allowed := map[string]bool{"no_segments": true, "capture_queued": true, "schedule_end": true, "probe_cooldown": true}
	counts := make(map[string]int, len(allowed))
	broadcasts := make([]ObservedBroadcast, 0)
	if j == nil {
		return counts, broadcasts, false, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	present := false
	active := make(map[string]time.Time)
	for i := monitorEventBackups; i >= 0; i-- {
		path := j.path
		if i > 0 {
			path = fmt.Sprintf("%s.%d", j.path, i)
		}
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return counts, broadcasts, present, err
		}
		present = true
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 4096), EventRotateBytes+4096)
		for scanner.Scan() {
			var ev MonitorEvent
			if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.At.IsZero() || ev.At.After(until) {
				continue
			}
			if allowed[ev.Code] && !ev.At.Before(since) {
				counts[ev.Code]++
			}
			if ev.ChannelID == "" {
				continue
			}
			switch ev.Code {
			case "twitch_stream_online":
				// Ignore duplicate/replayed online events while a broadcast
				// is open. Without an offline boundary it is NOT a miss.
				if _, seen := active[ev.ChannelID]; !seen {
					active[ev.ChannelID] = ev.At
				}
			case "twitch_stream_offline":
				if start, seen := active[ev.ChannelID]; seen {
					// A multi-day connection gap may cause unrelated sessions
					// to be paired. Be conservative about such intervals.
					if ev.At.After(start) && ev.At.Sub(start) <= 48*time.Hour && !ev.At.Before(since) {
						broadcasts = append(broadcasts, ObservedBroadcast{ChannelID: ev.ChannelID, Start: start, End: ev.At})
					}
					delete(active, ev.ChannelID)
				}
			}
		}
		scanErr := scanner.Err()
		closeErr := file.Close()
		if scanErr != nil {
			return counts, broadcasts, present, scanErr
		}
		if closeErr != nil {
			return counts, broadcasts, present, closeErr
		}
	}
	return counts, broadcasts, present, nil
}
