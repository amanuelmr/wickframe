// SPDX-License-Identifier: AGPL-3.0-only

package session

import (
	"sync"
	"time"
	_ "time/tzdata" // New York's rules wherever the system has no zone database
)

type date struct {
	m time.Month
	d int
}

type dayKind int8

const (
	_ dayKind = iota
	closed
	earlyClose // regular hours end at 13:00, extended hours at 17:00
)

var (
	newYork = mustZone("America/New_York")

	usRegular  = Calendar{Zone: newYork, days: usDays}
	usExtended = Calendar{Zone: newYork, Extended: true, days: usDays}
	fx         = Calendar{Zone: newYork, fx: true, days: func(int) map[date]dayKind { return nil }}
)

func mustZone(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err) // time/tzdata is embedded
	}
	return l
}

// unscheduled are the closures no rule makes, such as national days of
// mourning; add each one NYSE announces.
var unscheduled = map[int][]date{
	2012: {{time.October, 29}, {time.October, 30}}, // Hurricane Sandy
	2018: {{time.December, 5}},                     // President George H. W. Bush
	2025: {{time.January, 9}},                      // President Jimmy Carter
}

var usYears sync.Map // year → map[date]dayKind

// usDays returns the NYSE holidays and early closes of a year, from the rules
// NYSE publishes with its calendar.
func usDays(y int) map[date]dayKind {
	if v, ok := usYears.Load(y); ok {
		return v.(map[date]dayKind)
	}
	days := map[date]dayKind{}
	add := func(t time.Time, k dayKind) { days[date{t.Month(), t.Day()}] = k }
	on := func(m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	// A holiday on a Saturday is observed the Friday before and one on a
	// Sunday the Monday after, except New Year's Day, which a Saturday skips,
	// as the Friday before ends the previous year.
	observed := func(t time.Time) time.Time {
		if t.Weekday() == time.Saturday {
			return t.AddDate(0, 0, -1)
		}
		if t.Weekday() == time.Sunday {
			return t.AddDate(0, 0, 1)
		}
		return t
	}
	if ny := on(time.January, 1); ny.Weekday() != time.Saturday {
		add(observed(ny), closed)
	}
	add(nthWeekday(y, time.January, time.Monday, 3), closed)                // Martin Luther King Jr. Day
	add(nthWeekday(y, time.February, time.Monday, 3), closed)               // Washington's Birthday
	add(easter(y).AddDate(0, 0, -2), closed)                                // Good Friday
	add(nthWeekday(y, time.June, time.Monday, 1).AddDate(0, 0, -7), closed) // Memorial Day, May's last Monday
	if y >= 2022 {
		add(observed(on(time.June, 19)), closed) // Juneteenth
	}
	add(observed(on(time.July, 4)), closed)
	add(nthWeekday(y, time.September, time.Monday, 1), closed) // Labor Day
	thanksgiving := nthWeekday(y, time.November, time.Thursday, 4)
	add(thanksgiving, closed)
	add(observed(on(time.December, 25)), closed)

	// Early closes fall on the day before Independence Day and Christmas when
	// that is a Monday to Thursday, and on the day after Thanksgiving.
	for _, t := range []time.Time{on(time.July, 3), on(time.December, 24)} {
		if wd := t.Weekday(); wd >= time.Monday && wd <= time.Thursday {
			add(t, earlyClose)
		}
	}
	add(thanksgiving.AddDate(0, 0, 1), earlyClose)
	for _, d := range unscheduled[y] {
		days[d] = closed
	}
	v, _ := usYears.LoadOrStore(y, days)
	return v.(map[date]dayKind)
}

// nthWeekday returns the nth wd of a month.
func nthWeekday(y int, m time.Month, wd time.Weekday, n int) time.Time {
	first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, (int(wd-first.Weekday())+7)%7+7*(n-1))
}

// easter returns Easter Sunday of a Gregorian year (the anonymous Gregorian
// algorithm, Meeus/Jones/Butcher).
func easter(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(y, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}
