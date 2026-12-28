// SPDX-License-Identifier: AGPL-3.0-only

package session

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// The NYSE calendar as published at https://www.nyse.com/markets/hours-calendars
// on 2026-12-25, which lists 2026 to 2028.
var (
	nyseHolidays = map[int][]string{
		2026: {"01-01", "01-19", "02-16", "04-03", "05-25", "06-19", "07-03", "09-07", "11-26", "12-25"},
		2027: {"01-01", "01-18", "02-15", "03-26", "05-31", "06-18", "07-05", "09-06", "11-25", "12-24"},
	}
	nyseEarlyCloses = map[int][]string{
		2026: {"11-27", "12-24"},
		2027: {"11-26"},
	}
)

func TestTheUSCalendarMatchesNYSEsPublishedHolidaysAndEarlyCloses(t *testing.T) {
	c, _ := Lookup(USEquities)
	for y := 2026; y <= 2027; y++ {
		var holidays, early []string
		for d := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() == y; d = d.AddDate(0, 0, 1) {
			wd := d.Weekday()
			h, ok := c.Day(d.Date())
			switch {
			case !ok && wd != time.Saturday && wd != time.Sunday:
				holidays = append(holidays, d.Format("01-02"))
			case ok && h.Close.Hour() == 13:
				early = append(early, d.Format("01-02"))
			}
		}
		if !slices.Equal(holidays, nyseHolidays[y]) {
			t.Errorf("%d holidays %v, want %v", y, holidays, nyseHolidays[y])
		}
		if !slices.Equal(early, nyseEarlyCloses[y]) {
			t.Errorf("%d early closes %v, want %v", y, early, nyseEarlyCloses[y])
		}
	}
	// 2028 opens on a Saturday New Year's Day, which no Friday makes up for,
	// and has an early close on Monday, July 3.
	for _, tc := range []struct {
		m       time.Month
		d       int
		trading bool
		close   int
	}{{time.January, 3, true, 16}, {time.July, 3, true, 13}, {time.July, 4, false, 0}, {time.November, 24, true, 13}} {
		h, ok := c.Day(2028, tc.m, tc.d)
		if ok != tc.trading || ok && h.Close.Hour() != tc.close {
			t.Errorf("2028-%02d-%02d = %v %v, want trading %v until %d:00", tc.m, tc.d, h, ok, tc.trading, tc.close)
		}
	}
	if _, ok := c.Day(2027, time.December, 31); !ok {
		t.Error("Friday 2027-12-31 is closed, want it a trading day before the Saturday New Year's Day")
	}
	if _, ok := c.Day(2025, time.January, 9); ok {
		t.Error("2025-01-09, the national day of mourning, is a trading day")
	}
}

func TestSessionsKeepNewYorksHoursAcrossDaylightSavingTime(t *testing.T) {
	regular, _ := Lookup(USEquities)
	extended, _ := Lookup(USEquitiesExtended)
	for _, tc := range []struct {
		c           *Calendar
		y           int
		m           time.Month
		d           int
		open, close string // UTC
	}{
		{regular, 2026, time.March, 6, "14:30", "21:00"},      // EST
		{regular, 2026, time.March, 9, "13:30", "20:00"},      // EDT from Sunday the 8th
		{extended, 2026, time.March, 9, "08:00", "00:00"},     // 04:00 to 20:00 New York
		{extended, 2026, time.November, 27, "09:00", "22:00"}, // early close, EST
		{regular, 2026, time.November, 27, "14:30", "18:00"},
	} {
		h, ok := tc.c.Day(tc.y, tc.m, tc.d)
		got := fmt.Sprintf("%s-%s", h.Open.UTC().Format("15:04"), h.Close.UTC().Format("15:04"))
		if want := tc.open + "-" + tc.close; !ok || got != want {
			t.Errorf("%d-%02d-%02d extended %v: %s %v, want %s", tc.y, tc.m, tc.d, tc.c.Extended, got, ok, want)
		}
	}
}

func TestTheNextSessionSkipsNightsWeekendsAndHolidays(t *testing.T) {
	c, _ := Lookup(USEquities)
	utc := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct{ at, open string }{
		{"2026-12-23T15:00:00Z", "2026-12-23T14:30:00Z"}, // in session
		{"2026-12-23T21:00:00Z", "2026-12-24T14:30:00Z"}, // after the close
		{"2026-12-24T18:00:00Z", "2026-12-28T14:30:00Z"}, // after the early close, over Christmas and the weekend
		{"2027-03-25T22:00:00Z", "2027-03-29T13:30:00Z"}, // over Good Friday
	} {
		if got := c.NextSession(utc(tc.at)).Open; !got.Equal(utc(tc.open)) {
			t.Errorf("NextSession(%s) opens %s, want %s", tc.at, got.UTC().Format(time.RFC3339), tc.open)
		}
	}
	if !c.Open(utc("2026-12-24T17:59:00Z")) || c.Open(utc("2026-12-24T18:00:00Z")) {
		t.Error("Christmas Eve's session does not end at 13:00 New York")
	}
	if !c.TradingDay(utc("2026-12-24T00:00:00Z")) || c.TradingDay(utc("2026-12-25T00:00:00Z")) {
		t.Error("the daily labels of Christmas Eve and Christmas are the wrong way round")
	}
}

func TestTheUSRulesHoldForEveryYear(t *testing.T) {
	c, _ := Lookup(USEquities)
	for y := 1999; y <= 2099; y++ {
		var holidays int
		for d := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() == y; d = d.AddDate(0, 0, 1) {
			if _, ok := c.Day(d.Date()); !ok && d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
				holidays++
			}
		}
		// Nine holidays before Juneteenth, ten after, less a Saturday New
		// Year's Day, plus unscheduled closures.
		want := 9
		if y >= 2022 {
			want = 10
		}
		if time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Weekday() == time.Saturday {
			want--
		}
		want += len(unscheduled[y])
		if holidays != want {
			t.Errorf("%d has %d holidays on weekdays, want %d", y, holidays, want)
		}
	}
}

func TestFXTradesFromSunday17ToFriday17NewYork(t *testing.T) {
	c, _ := Lookup(FX)
	ny := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, c.Zone)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for at, open := range map[string]bool{
		"2026-12-27 16:59": false, "2026-12-27 17:00": true, // Sunday
		"2026-12-28 17:00": true, "2026-12-30 03:00": true,
		"2027-01-01 16:59": true, "2027-01-01 17:00": false, // Friday
		"2027-01-02 12:00": false,
		// Summer time: still 17:00 New York, an hour earlier in UTC.
		"2027-07-04 17:00": true, "2027-07-09 17:00": false,
	} {
		if got := c.Open(ny(at)); got != open {
			t.Errorf("Open at %s New York = %v, want %v", at, got, open)
		}
	}
	// Monday's trading date opens on Sunday; Saturday and Sunday have none.
	if h, ok := c.Day(2026, time.December, 28); !ok || !h.Open.Equal(ny("2026-12-27 17:00")) || !h.Close.Equal(ny("2026-12-28 17:00")) {
		t.Errorf("Monday 2026-12-28 = %v %v, want Sunday 17:00 to Monday 17:00", h, ok)
	}
	if _, ok := c.Day(2027, time.January, 3); ok {
		t.Error("Sunday 2027-01-03 is a trading date")
	}
	if h := c.NextSession(ny("2027-01-02 12:00")); !h.Open.Equal(ny("2027-01-03 17:00")) {
		t.Errorf("the session after Saturday opens %v, want Sunday 17:00", h.Open)
	}
}
