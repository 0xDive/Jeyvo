package recorder

import (
	"testing"
	"time"
)

func scheduled(days []int, start, end string) Automation {
	return Automation{Mode: "window", Timezone: "Europe/Riga", Windows: []Window{{Days: days, Start: start, End: end}}}
}

func TestAutomationSchedulesAndWeekBoundary(t *testing.T) {
	a := scheduled([]int{1}, "22:00", "02:00")
	if err := Validate(a); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Europe/Riga")
	at := func(year int, month time.Month, day, h, min int) time.Time {
		return time.Date(year, month, day, h, min, 0, 0, loc)
	}
	cases := []struct {
		at   time.Time
		open bool
	}{
		{at(2026, time.October, 12, 21, 59), false}, // Monday
		{at(2026, time.October, 12, 22, 0), true},
		{at(2026, time.October, 13, 1, 59), true},
		{at(2026, time.October, 13, 2, 0), false},
		{at(2026, time.October, 14, 1, 30), false},
	}
	for _, c := range cases {
		if got := AllowsAt(a, c.at); got != c.open {
			t.Errorf("%s: want %v got %v", c.at, c.open, got)
		}
	}
	for _, c := range []struct{ from, want time.Time }{
		{at(2026, time.October, 12, 21, 59), at(2026, time.October, 12, 22, 0)},
		{at(2026, time.October, 13, 1, 30), at(2026, time.October, 13, 2, 0)},
		{at(2026, time.October, 13, 2, 30), at(2026, time.October, 19, 22, 0)},
	} {
		next := NextTransition(a, c.from)
		if next == nil || !next.Equal(c.want) {
			t.Errorf("next from %v got %v want %v", c.from, next, c.want)
		}
	}
	// A Sunday overnight period remains eligible after the week rolls to Monday.
	sunday := scheduled([]int{7}, "23:00", "04:00")
	if !AllowsAt(sunday, at(2026, time.October, 12, 3, 0)) {
		t.Fatal("cross-week overnight excluded")
	}
	if AllowsAt(sunday, at(2026, time.October, 12, 4, 0)) {
		t.Fatal("cross-week period did not end")
	}
}

func TestAutomationOverlapAndTimezone(t *testing.T) {
	a := scheduled([]int{2}, "10:00", "14:00")
	a.Windows = append(a.Windows, Window{Days: []int{2}, Start: "12:00", End: "18:00"})
	loc, _ := time.LoadLocation("Europe/Riga")
	at := time.Date(2026, time.October, 13, 13, 30, 0, 0, loc)
	next := NextTransition(a, at)
	expected := time.Date(2026, time.October, 13, 18, 0, 0, 0, loc)
	if next == nil || !next.Equal(expected) {
		t.Fatalf("overlap transition %v; expected %v", next, expected)
	}
	// Explicit UTC timezone must not depend on the host timezone.
	a = Automation{Mode: "window", Timezone: "UTC", Windows: []Window{{Days: []int{2}, Start: "10:00", End: "11:00"}}}
	if !AllowsAt(a, time.Date(2026, time.October, 13, 10, 30, 0, 0, time.UTC)) {
		t.Fatal("UTC window closed")
	}
	if AllowsAt(a, time.Date(2026, time.October, 13, 11, 0, 0, 0, time.UTC)) {
		t.Fatal("UTC window did not close")
	}
	if !AllowsAt(Automation{}, time.Now()) {
		t.Fatal("legacy channel should remain always-on")
	}
}

func TestAutomationValidation(t *testing.T) {
	cases := []Automation{
		{Mode: "cron"}, {Mode: "window"},
		scheduled([]int{}, "10:00", "11:00"), scheduled([]int{1, 1}, "10:00", "11:00"),
		scheduled([]int{8}, "10:00", "11:00"), scheduled([]int{1}, "25:00", "11:00"),
		scheduled([]int{1}, "10:00", "10:00"),
		{Mode: "window", Timezone: "Invalid/Timezone", Windows: []Window{{Days: []int{1}, Start: "10:00", End: "12:00"}}},
		{Priority: -1}, {Priority: 11}, {PauseAfterErrors: 2, PauseMinutes: 1},
		{PauseAfterErrors: 3, PauseMinutes: 0}, {PauseAfterErrors: 3, PauseMinutes: 1441},
	}
	for i, c := range cases {
		if err := Validate(c); err == nil {
			t.Errorf("case %d should fail: %+v", i, c)
		}
	}
	if err := Validate(Automation{Priority: 10, PauseAfterErrors: 3, PauseMinutes: 10}); err != nil {
		t.Fatal(err)
	}
}
