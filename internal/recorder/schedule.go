// Package recorder owns recording schedules and concurrent capture admission.
// It does not depend on the application manager or media transports.
package recorder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // IANA schedules must also work on Windows.
)

// ISO weekdays: Monday=1, ..., Sunday=7. A window that ends before its
// start continues into the following day (including into the next week).
type Window struct {
	Days  []int  `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}

type Automation struct {
	Mode             string   `json:"mode,omitempty"`     // always (default), window
	Timezone         string   `json:"timezone,omitempty"` // IANA, empty = host local
	Windows          []Window `json:"windows,omitempty"`
	Priority         int      `json:"priority,omitempty"`           // 0..10, higher wins among waiting channels
	PauseAfterErrors int      `json:"pause_after_errors,omitempty"` // 0 = disabled
	PauseMinutes     int      `json:"pause_minutes,omitempty"`
}

// Nested automation keys must be explicit; silently ignored typos are unsafe
// for schedules that determine when recording is allowed.
func Decode(raw json.RawMessage, dest *Automation) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dest)
}

func minuteOfDay(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' || s[3] < '0' || s[3] > '9' || s[4] < '0' || s[4] > '9' {
		return 0, errors.New("время должно быть в формате ЧЧ:ММ")
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	if h > 23 || m > 59 {
		return 0, errors.New("время должно быть в пределах 00:00–23:59")
	}
	return h*60 + m, nil
}

func Location(a Automation) (*time.Location, error) {
	if a.Timezone == "" {
		return time.Local, nil
	}
	if len(a.Timezone) > 100 || strings.ContainsAny(a.Timezone, "\x00\r\n\\") {
		return nil, errors.New("неверный часовой пояс")
	}
	loc, err := time.LoadLocation(a.Timezone)
	if err != nil {
		return nil, errors.New("неизвестный часовой пояс IANA")
	}
	return loc, nil
}

func Validate(a Automation) error {
	if a.Mode != "" && a.Mode != "always" && a.Mode != "window" {
		return errors.New("режим расписания: always или window")
	}
	if _, err := Location(a); err != nil {
		return err
	}
	if a.Priority < 0 || a.Priority > 10 {
		return errors.New("приоритет должен быть 0–10")
	}
	if a.PauseAfterErrors != 0 && (a.PauseAfterErrors < 3 || a.PauseAfterErrors > 100) {
		return errors.New("пауза при ошибках: после 3–100 неудачных проверок, либо 0 (отключено)")
	}
	if a.PauseMinutes < 0 || a.PauseMinutes > 1440 || (a.PauseAfterErrors > 0 && a.PauseMinutes < 1) {
		return errors.New("пауза при ошибках: 1–1440 минут")
	}
	if len(a.Windows) > 21 {
		return errors.New("не более 21 временного окна для канала")
	}
	if a.Mode == "window" && len(a.Windows) == 0 {
		return errors.New("добавьте хотя бы одно окно расписания")
	}
	for i, w := range a.Windows {
		start, e := minuteOfDay(w.Start)
		if e != nil {
			return fmt.Errorf("окно %d: начало — %w", i+1, e)
		}
		end, e := minuteOfDay(w.End)
		if e != nil {
			return fmt.Errorf("окно %d: конец — %w", i+1, e)
		}
		if start == end {
			return fmt.Errorf("окно %d: начало должно отличаться от окончания", i+1)
		}
		if len(w.Days) == 0 || len(w.Days) > 7 {
			return fmt.Errorf("окно %d: выберите дни недели", i+1)
		}
		seen := make(map[int]bool)
		for _, day := range w.Days {
			if day < 1 || day > 7 || seen[day] {
				return fmt.Errorf("окно %d: неверные или повторяющиеся дни недели", i+1)
			}
			seen[day] = true
		}
	}
	return nil
}

func isoWeekday(day time.Weekday) int { return (int(day)+6)%7 + 1 }

// AllowsAt has no side effects; it checks both today's intervals and
// those beginning yesterday (for overnight windows).
func AllowsAt(a Automation, now time.Time) bool {
	if a.Mode != "window" {
		return true
	}
	loc, err := Location(a)
	if err != nil {
		return false
	}
	local := now.In(loc)
	minute := local.Hour()*60 + local.Minute()
	today, yesterday := isoWeekday(local.Weekday()), isoWeekday(local.AddDate(0, 0, -1).Weekday())
	for _, w := range a.Windows {
		from, e1 := minuteOfDay(w.Start)
		to, e2 := minuteOfDay(w.End)
		if e1 != nil || e2 != nil || from == to {
			continue
		}
		for _, d := range w.Days {
			if from < to && d == today && minute >= from && minute < to {
				return true
			}
			if from > to && ((d == today && minute >= from) || (d == yesterday && minute < to)) {
				return true
			}
		}
	}
	return false
}

// localBoundaryInstants handles repeated wall-clock minutes when daylight
// saving time ends. time.Date alone silently chooses just one of the two
// instants; adding both avoids showing a misleading calendar interval.
func localBoundaryInstants(date time.Time, minute int, loc *time.Location) []time.Time {
	y, mon, day := date.Date()
	wall := time.Date(y, mon, day, minute/60, minute%60, 0, 0, time.UTC)
	offsets := map[int]bool{}
	for _, delta := range []time.Duration{-24 * time.Hour, -12 * time.Hour, 0, 12 * time.Hour, 24 * time.Hour} {
		_, seconds := wall.Add(delta).In(loc).Zone()
		offsets[seconds] = true
	}
	var results []time.Time
	for offset := range offsets {
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		local := candidate.In(loc)
		ly, lm, ld := local.Date()
		if ly == y && lm == mon && ld == day && local.Hour() == minute/60 && local.Minute() == minute%60 {
			results = append(results, candidate)
		}
	}
	return results
}

// A timezone shift may jump over a configured wall-clock boundary (spring
// forward). Detect the actual instant when AllowsAt changes by also
// testing the timezone transition itself.
func timezoneTransitionsAround(date time.Time, loc *time.Location) []time.Time {
	from := date.AddDate(0, 0, -2).UTC()
	to := date.AddDate(0, 0, 10).UTC()
	prev := from
	_, previousOffset := prev.In(loc).Zone()
	var result []time.Time
	for next := prev.Add(6 * time.Hour); !next.After(to); next = next.Add(6 * time.Hour) {
		_, nextOffset := next.In(loc).Zone()
		if nextOffset != previousOffset {
			lo, hi := prev.Unix(), next.Unix()
			for hi-lo > 1 {
				mid := lo + (hi-lo)/2
				_, offset := time.Unix(mid, 0).In(loc).Zone()
				if offset == previousOffset {
					lo = mid
				} else {
					hi = mid
				}
			}
			result = append(result, time.Unix(hi, 0).UTC())
		}
		prev = next
		previousOffset = nextOffset
	}
	return result
}

// A transition is a *change* of permitted state, not the end of an individual
// overlapping window. Return nil for an always-on channel.
func NextTransition(a Automation, now time.Time) *time.Time {
	if a.Mode != "window" {
		return nil
	}
	loc, err := Location(a)
	if err != nil {
		return nil
	}
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	var boundaries []time.Time
	for offset := -1; offset <= 8; offset++ {
		date := today.AddDate(0, 0, offset)
		for _, w := range a.Windows {
			from, e1 := minuteOfDay(w.Start)
			to, e2 := minuteOfDay(w.End)
			if e1 != nil || e2 != nil || from == to {
				continue
			}
			match := false
			for _, day := range w.Days {
				if day == isoWeekday(date.Weekday()) {
					match = true
					break
				}
			}
			if !match {
				continue
			}
			endDay := date
			if to < from {
				endDay = date.AddDate(0, 0, 1)
			}
			for _, boundary := range append(localBoundaryInstants(date, from, loc), localBoundaryInstants(endDay, to, loc)...) {
				if boundary.After(now) {
					boundaries = append(boundaries, boundary)
				}
			}
		}
	}
	for _, shift := range timezoneTransitionsAround(today, loc) {
		if shift.After(now) {
			boundaries = append(boundaries, shift)
		}
	}
	sort.Slice(boundaries, func(i, j int) bool { return boundaries[i].Before(boundaries[j]) })
	currently := AllowsAt(a, now)
	for _, b := range boundaries {
		if AllowsAt(a, b.Add(time.Second)) != currently {
			value := b.UTC()
			return &value
		}
	}
	return nil
}

var ErrScheduledEnd = errors.New("окно расписания завершено")

// A session is canceled within 2 seconds of the configured schedule closing.
// This uses a child context: the channel worker stays alive for the next slot.
func CaptureContext(parent context.Context, a Automation) (context.Context, context.CancelFunc) {
	if a.Mode != "window" {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancelCause(parent)
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		defer close(done)
		for {
			if !AllowsAt(a, time.Now()) {
				cancel(ErrScheduledEnd)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return ctx, func() { cancel(context.Canceled); <-done }
}
