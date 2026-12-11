package app

// Historical analytics never probes a streamer or infers broadcasts from
// empty schedule windows. It reads durable recording metadata and the bounded
// diagnostic event journal; these are the only facts the recorder possesses.

import (
	"errors"
	"sort"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

type AnalyticsTotals struct {
	Recordings        int     `json:"recordings"`
	Complete          int     `json:"complete"`
	Incomplete        int     `json:"incomplete"`
	Interrupted       int     `json:"interrupted"`
	InProgress        int     `json:"in_progress"`
	Other             int     `json:"other"`
	Bytes             int64   `json:"bytes"`
	DurationSeconds   float64 `json:"duration_seconds"`
	MissingSegments   uint64  `json:"missing_segments"`
	Reconnects        int     `json:"reconnects"`
	SegmentRetries    uint64  `json:"segment_retries"`
	RecoveredSegments uint64  `json:"recovered_segments"`
}

type AnalyticsDay struct {
	Date string `json:"date"` // UTC date, YYYY-MM-DD
	AnalyticsTotals
}

type AnalyticsChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	AnalyticsTotals
}

type AnalyticsIncidents struct {
	LiveWithoutSegments int  `json:"live_without_segments"`
	WaitingForSlot      int  `json:"waiting_for_slot"`
	ScheduleStops       int  `json:"schedule_stops"`
	ProbeCooldowns      int  `json:"probe_cooldowns"`
	EventsAvailable     bool `json:"events_available"`
	TwitchObserved      int  `json:"twitch_observed"`
	TwitchWithoutRecord int  `json:"twitch_without_record"`
}

// AnalyticsAttention describes recent captures that ended incompletely.
// These are capture outcomes, not FFmpeg verification failures. Only IDs and
// non-sensitive metadata are exposed; filesystem paths and reasons stay private.
type AnalyticsAttention struct {
	ID              string    `json:"id"`
	ChannelID       string    `json:"channel_id"`
	Name            string    `json:"name"`
	StartedAt       time.Time `json:"started_at"`
	Status          string    `json:"status"`
	Bytes           int64     `json:"bytes"`
	DurationSeconds float64   `json:"duration_seconds"`
	MissingSegments uint64    `json:"missing_segments"`
}

type AnalyticsSummary struct {
	From        time.Time            `json:"from"`
	Until       time.Time            `json:"until"`
	Days        int                  `json:"days"`
	Timezone    string               `json:"timezone"`
	Totals      AnalyticsTotals      `json:"totals"`
	Daily       []AnalyticsDay       `json:"daily"`
	Channels    []AnalyticsChannel   `json:"channels"`
	Incidents   AnalyticsIncidents   `json:"incidents"`
	Methodology string               `json:"methodology"`
	Attention   []AnalyticsAttention `json:"attention"`
}

func analyticsDays(days int) (int, error) {
	switch days {
	case 7, 30, 90:
		return days, nil
	default:
		return 0, errors.New("период: 7, 30 или 90 дней")
	}
}

func analyticsCaptureState(r Record) string {
	switch r.Status {
	case "done":
		switch {
		case r.CaptureEndState == "incomplete" || r.MissingSegments > 0:
			return "incomplete"
		case r.CaptureEndState == "interrupted":
			return "interrupted"
		case r.CaptureEndState == "stopped":
			return "other"
		default:
			return "complete"
		}
	case "incomplete":
		return "incomplete"
	case "interrupted":
		return "interrupted"
	case "recording", "finalizing":
		return "in_progress"
	default:
		return "other"
	}
}

func (total *AnalyticsTotals) addRecording(r Record) {
	total.Recordings++
	switch analyticsCaptureState(r) {
	case "complete":
		total.Complete++
	case "incomplete":
		total.Incomplete++
	case "interrupted":
		total.Interrupted++
	case "in_progress":
		total.InProgress++
	default:
		total.Other++
	}

	if r.Bytes > 0 {
		total.Bytes += r.Bytes
	}
	if r.DurationSeconds > 0 {
		total.DurationSeconds += r.DurationSeconds
	}
	total.MissingSegments += r.MissingSegments
	if r.Reconnects > 0 {
		total.Reconnects += r.Reconnects
	}
	total.SegmentRetries += r.SegmentRetries
	total.RecoveredSegments += r.RecoveredSegments
}

func buildAnalytics(data DiskState, journal *EventJournal, now time.Time, days int) (AnalyticsSummary, error) {
	if _, err := analyticsDays(days); err != nil {
		return AnalyticsSummary{}, err
	}
	now = now.UTC()
	// UTC midnight buckets: the same record cannot jump dates depending on
	// who opens the dashboard or on daylight-saving changes.
	from := now.Truncate(24*time.Hour).AddDate(0, 0, -(days - 1))
	out := AnalyticsSummary{
		From: from, Until: now, Days: days, Timezone: "UTC",
		Daily: make([]AnalyticsDay, days), Channels: []AnalyticsChannel{}, Attention: []AnalyticsAttention{},
		Methodology: "Общее количество эфиров на платформе неизвестно. Подсчёт эфиров Twitch без записи возможен только для наблюдавшихся пар EventSub online/offline, если в их интервале нет локального видео. При отсутствии подписки, сбое EventSub или утрате событий результат неизвестен. Ожидание слота не доказывает потерю эфира. Журнал ротируется, старые события могут отсутствовать.",
	}
	byDate := make(map[string]int, days)
	for i := range out.Daily {
		date := now.AddDate(0, 0, -(days - 1 - i)).Format("2006-01-02")
		out.Daily[i].Date = date
		byDate[date] = i
	}
	current := make(map[string]Channel, len(data.Channels))
	for _, ch := range data.Channels {
		current[ch.ID] = ch
	}
	channels := make(map[string]*AnalyticsChannel)
	for _, rec := range data.Recordings {
		if rec.StartedAt.IsZero() || rec.StartedAt.Before(from) || rec.StartedAt.After(now) {
			continue
		}
		out.Totals.addRecording(rec)
		status := analyticsCaptureState(rec)
		if rec.ID != "" && (status == "incomplete" || status == "interrupted") {
			// Keep only the latest eight; old historical data never grows the API.
			out.Attention = append(out.Attention, AnalyticsAttention{
				ID: rec.ID, ChannelID: rec.ChannelID, Name: redactDiagnostics(rec.Name),
				StartedAt: rec.StartedAt, Status: status,
				Bytes: rec.Bytes, DurationSeconds: rec.DurationSeconds,
				MissingSegments: rec.MissingSegments,
			})
			sort.Slice(out.Attention, func(i, j int) bool {
				if out.Attention[i].StartedAt.Equal(out.Attention[j].StartedAt) {
					return out.Attention[i].ID > out.Attention[j].ID
				}
				return out.Attention[i].StartedAt.After(out.Attention[j].StartedAt)
			})
			if len(out.Attention) > 8 {
				out.Attention = out.Attention[:8]
			}
		}
		if idx, exists := byDate[rec.StartedAt.UTC().Format("2006-01-02")]; exists {
			out.Daily[idx].AnalyticsTotals.addRecording(rec)
		}
		if rec.ChannelID == "" {
			continue
		}
		stat := channels[rec.ChannelID]
		if stat == nil {
			ch, found := current[rec.ChannelID]
			name := rec.Name
			if found {
				name = ch.Name
			}
			stat = &AnalyticsChannel{ID: rec.ChannelID, Name: redactDiagnostics(name), Enabled: found && ch.Enabled}
			channels[rec.ChannelID] = stat
		}
		stat.AnalyticsTotals.addRecording(rec)
	}
	// Include currently configured channels with zero recordings. Otherwise a
	// channel whose schedule never captured anything disappears from analysis.
	for _, ch := range data.Channels {
		if _, exists := channels[ch.ID]; !exists {
			channels[ch.ID] = &AnalyticsChannel{ID: ch.ID, Name: redactDiagnostics(ch.Name), Enabled: ch.Enabled}
		}
	}
	for _, row := range channels {
		out.Channels = append(out.Channels, *row)
	}
	sort.Slice(out.Channels, func(i, j int) bool {
		if out.Channels[i].Recordings != out.Channels[j].Recordings {
			return out.Channels[i].Recordings > out.Channels[j].Recordings
		}
		return out.Channels[i].Name < out.Channels[j].Name
	})
	if journal != nil {
		counts, broadcasts, present, err := journal.JournalAnalytics(from, now)
		if err != nil {
			return out, err
		}
		out.Incidents.EventsAvailable = present
		out.Incidents.LiveWithoutSegments = counts["no_segments"]
		out.Incidents.WaitingForSlot = counts["capture_queued"]
		out.Incidents.ScheduleStops = counts["schedule_end"]
		out.Incidents.ProbeCooldowns = counts["probe_cooldown"]
		out.Incidents.TwitchObserved = len(broadcasts)
		for _, broadcast := range broadcasts {
			if !broadcastWasRecorded(data.Recordings, broadcast) {
				out.Incidents.TwitchWithoutRecord++
			}
		}
	}
	return out, nil
}

// A record is matched when its actual capture interval overlaps the observed
// online/offline interval. Allow a two-minute margin for delayed EventSub and
// HLS notifications. Ambiguous cases err toward *not* declaring a miss.
func broadcastWasRecorded(records []Record, stream ObservedBroadcast) bool {
	for _, rec := range records {
		if rec.ChannelID != stream.ChannelID || rec.Bytes <= 0 || rec.StartedAt.IsZero() {
			continue
		}
		if rec.StartedAt.After(stream.End.Add(2 * time.Minute)) {
			continue
		}
		if rec.EndedAt != nil && rec.EndedAt.Before(stream.Start.Add(-2*time.Minute)) {
			continue
		}
		return true
	}
	return false
}

type CalendarSlot struct {
	ChannelID string    `json:"channel_id"`
	Name      string    `json:"name"`
	Timezone  string    `json:"timezone"`
	Priority  int       `json:"priority"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Ongoing   bool      `json:"ongoing"`
}

type CalendarResult struct {
	From      time.Time      `json:"from"`
	Until     time.Time      `json:"until"`
	Slots     []CalendarSlot `json:"slots"`
	Always    []string       `json:"always"`
	Disabled  int            `json:"disabled"`
	Truncated bool           `json:"truncated"`
	Note      string         `json:"note"`
}

// calendarFromSchedules uses the same transition function as the capture
// worker. Overlapping windows are merged automatically, and the result is
// an *allowed recording interval*, never a promised live broadcast.
func calendarFromSchedules(data DiskState, now time.Time, days int) (CalendarResult, error) {
	if days != 7 && days != 14 {
		return CalendarResult{}, errors.New("календарь: 7 или 14 дней")
	}
	now = now.UTC()
	until := now.AddDate(0, 0, days)
	out := CalendarResult{
		From: now, Until: until, Slots: []CalendarSlot{}, Always: []string{},
		Note: "Окна означают разрешённые часы записи, а не расписание эфиров. Каналы без расписания работают круглосуточно. Время интервалов передаётся в UTC, отображение — в часовом поясе браузера.",
	}
	const capSlots = 600
	for _, ch := range data.Channels {
		if !ch.Enabled {
			out.Disabled++
			continue
		}
		if ch.Automation.Mode != "window" {
			out.Always = append(out.Always, redactDiagnostics(ch.Name))
			continue
		}
		if recorder.Validate(ch.Automation) != nil {
			continue
		}
		zone := ch.Automation.Timezone
		if zone == "" {
			zone = time.Local.String()
		}
		cursor := now
		open := recorder.AllowsAt(ch.Automation, cursor)
		var start time.Time
		if open {
			start = now
		}
		// Max ~84 transitions per week for 21 windows; the bound protects
		// against erroneous schedules or a broken transition algorithm.
		for tries := 0; tries < 600 && cursor.Before(until); tries++ {
			transition := recorder.NextTransition(ch.Automation, cursor)
			boundary := until
			if transition != nil && transition.Before(until) {
				boundary = *transition
			}
			if open && boundary.After(start) {
				if len(out.Slots) >= capSlots {
					out.Truncated = true
					break
				}
				out.Slots = append(out.Slots, CalendarSlot{
					ChannelID: ch.ID, Name: redactDiagnostics(ch.Name), Timezone: zone,
					Priority: ch.Automation.Priority, Start: start, End: boundary,
					Ongoing: start.Equal(now),
				})
			}
			if !boundary.Before(until) {
				break
			}
			if !boundary.After(cursor) {
				break
			}
			cursor = boundary.Add(time.Second)
			open = recorder.AllowsAt(ch.Automation, cursor)
			if open {
				start = boundary
			}
		}
		if out.Truncated {
			break
		}
	}
	sort.Slice(out.Slots, func(i, j int) bool {
		if out.Slots[i].Start.Equal(out.Slots[j].Start) {
			return out.Slots[i].Name < out.Slots[j].Name
		}
		return out.Slots[i].Start.Before(out.Slots[j].Start)
	})
	sort.Strings(out.Always)
	return out, nil
}
