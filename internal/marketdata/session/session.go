// SPDX-License-Identifier: AGPL-3.0-only

// Package session holds the trading sessions of session-based markets
// (03-domain-model §2.5): a time zone, regular and extended hours, and a
// holiday calendar generated from rules rather than listed by date.
//
// Intraday bars open at real times. Daily and longer bars of a session market
// are labelled by their trading date: they open at that date's 00:00 UTC, so
// days, ISO weeks and months follow the exchange's calendar in UTC arithmetic.
package session

import (
	"time"
)

// Names of the calendars an instrument's Session refers to. 24x7 markets have
// none.
const (
	USEquities         = "us_equities"          // NYSE and Nasdaq regular hours
	USEquitiesExtended = "us_equities_extended" // with pre- and post-market hours
	// FX trades from Sunday 17:00 to Friday 17:00 New York; trading date D runs
	// from 17:00 on D−1, the convention OANDA's daily candles follow.
	FX = "fx"
)

// Calendar is a market's trading days and hours.
type Calendar struct {
	Zone     *time.Location
	Extended bool // whether pre- and post-market hours are in session
	fx       bool
	days     func(year int) map[date]dayKind
}

// Lookup returns the calendar an instrument's Session names, or false for a
// 24x7 market or an unknown name.
func Lookup(name string) (*Calendar, bool) {
	switch name {
	case USEquities:
		return &usRegular, true
	case USEquitiesExtended:
		return &usExtended, true
	case FX:
		return &fx, true
	}
	return nil, false
}

// Hours is one trading day's session, from Open to Close.
type Hours struct {
	Open, Close time.Time
}

// Day returns the session of the trading date y-m-d, or false if the market
// is closed all that day.
func (c *Calendar) Day(y int, m time.Month, d int) (Hours, bool) {
	wd := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Weekday()
	kind := c.days(y)[date{m, d}]
	if wd == time.Saturday || wd == time.Sunday || kind == closed {
		return Hours{}, false
	}
	at := func(hour, minute int) time.Time { return time.Date(y, m, d, hour, minute, 0, 0, c.Zone) }
	if c.fx {
		return Hours{time.Date(y, m, d-1, 17, 0, 0, 0, c.Zone), at(17, 0)}, true
	}
	h := Hours{c.Anchor(at(12, 0)), at(16, 0)}
	if kind == earlyClose {
		h.Close = at(13, 0)
	}
	if c.Extended {
		h.Open, h.Close = at(4, 0), h.Close.Add(4*time.Hour)
	}
	return h, true
}

// Anchor returns the regular open, 9:30 local time (17:00 for FX), of t's
// local date, whether or not the market trades that day: intraday bars of an
// hour or longer are counted from it.
func (c *Calendar) Anchor(t time.Time) time.Time {
	l := t.In(c.Zone)
	if c.fx {
		return time.Date(l.Year(), l.Month(), l.Day(), 17, 0, 0, 0, c.Zone)
	}
	return time.Date(l.Year(), l.Month(), l.Day(), 9, 30, 0, 0, c.Zone)
}

// Open reports whether the market is in session at t.
func (c *Calendar) Open(t time.Time) bool {
	return !t.Before(c.NextSession(t).Open)
}

// TradingDay reports whether the date of a daily bar's label t, its 00:00
// UTC, is a trading day.
func (c *Calendar) TradingDay(t time.Time) bool {
	_, ok := c.Day(t.UTC().Date())
	return ok
}

// NextSession returns the session that is open at t, or failing that the
// next one to open after it.
func (c *Calendar) NextSession(t time.Time) Hours {
	l := t.In(c.Zone)
	for day := time.Date(l.Year(), l.Month(), l.Day(), 12, 0, 0, 0, c.Zone); ; day = day.AddDate(0, 0, 1) {
		if h, ok := c.Day(day.Date()); ok && t.Before(h.Close) {
			return h
		}
	}
}
