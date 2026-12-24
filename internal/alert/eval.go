// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"encoding/json"
	"math"
)

// Num is an operand value. NaN means not available (an indicator warming up,
// or no bar to compare with), and is stored as JSON null.
type Num float64

// NA is a value not available.
var NA = Num(math.NaN())

func (n Num) ok() bool { return !math.IsNaN(float64(n)) }

// MarshalJSON writes NaN as null.
func (n Num) MarshalJSON() ([]byte, error) {
	if !n.ok() {
		return []byte("null"), nil
	}
	return json.Marshal(float64(n)) //nolint:wrapcheck // a float marshals
}

// UnmarshalJSON reads null as NaN.
func (n *Num) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*n = NA
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err //nolint:wrapcheck // says what failed
	}
	*n = Num(f)
	return nil
}

// Values are a condition's operands at one evaluation: A, the subject; B, what
// it is compared with or the channel's lower bound; Upper, the channel's upper
// bound; and Ref, A's value Condition.Bars closed bars earlier.
type Values struct {
	A     Num `json:"a"`
	B     Num `json:"b"`
	Upper Num `json:"upper"`
	Ref   Num `json:"ref"`
}

// ready reports whether every operand op needs is available.
func (v Values) ready(op Op) bool {
	switch op {
	case EntersChannel, ExitsChannel:
		return v.A.ok() && v.B.ok() && v.Upper.ok()
	case MovesUp, MovesDown:
		return v.A.ok() && v.Ref.ok() && v.Ref != 0
	case CrossesAbove, CrossesBelow, Crosses, GreaterThan, LessThan:
	}
	return v.A.ok() && v.B.ok()
}

// holds reports whether c is true at now, given prev, the values at the
// previous evaluation point if havePrev. Crossings follow the domain model:
// A crosses above B when A_prev <= B_prev and A_now > B_now, so touching and
// then moving above is one crossing and staying equal is none.
func (c Condition) holds(prev, now Values, havePrev bool) bool {
	if !now.ready(c.Op) {
		return false
	}
	havePrev = havePrev && prev.ready(c.Op)
	inside := func(v Values) bool { return v.B <= v.A && v.A <= v.Upper }
	switch c.Op {
	case CrossesAbove:
		return havePrev && prev.A <= prev.B && now.A > now.B
	case CrossesBelow:
		return havePrev && prev.A >= prev.B && now.A < now.B
	case Crosses:
		return havePrev && (prev.A <= prev.B && now.A > now.B || prev.A >= prev.B && now.A < now.B)
	case GreaterThan:
		return now.A > now.B
	case LessThan:
		return now.A < now.B
	case EntersChannel:
		return havePrev && !inside(prev) && inside(now)
	case ExitsChannel:
		return havePrev && inside(prev) && !inside(now)
	case MovesUp:
		return float64((now.A-now.Ref)/now.Ref)*100 >= c.Percent
	case MovesDown:
		return float64((now.Ref-now.A)/now.Ref)*100 >= c.Percent
	}
	return false
}

// Update is one candle update of an alert's series, with the condition's
// operands at it.
type Update struct {
	T      int64 // bar open time, Unix ms UTC
	Rev    int32 // 0, or more for a corrected closed bar
	Closed bool
	Now    int64 // wall time, Unix ms: re-arming counts it, except on late bars
	Values Values
	Late   bool // a bar recovered by backfill after an outage
	// Unavailable is an operand with no value for a forming tick, such as an
	// indicator whose series has closed the tick's bar already.
	Unavailable bool
}

// State is what an alert's evaluation keeps between updates (07-alerts §2.2),
// stored with every firing in one transaction. The zero value is a new
// alert's.
type State struct {
	LastClosedT   int64 `json:"lastClosedT"`
	LastClosedRev int32 `json:"lastClosedRev"`
	HaveClosed    bool  `json:"haveClosed"`

	PrevTick       Values `json:"prevTick"` // at the last evaluated update
	HavePrevTick   bool   `json:"havePrevTick"`
	LastClosed     Values `json:"lastClosed"` // at the last closed bar
	BeforeLast     Values `json:"beforeLast"` // at the closed bar before it, for a correction
	HaveLastClosed bool   `json:"haveLastClosed"`
	HaveBeforeLast bool   `json:"haveBeforeLast"`

	Armed     bool  `json:"armed"`     // every_time: may fire on the next true evaluation
	SeenFalse bool  `json:"seenFalse"` // every_time: false at least once since the last firing
	LastFired int64 `json:"lastFired"` // wall time of the last firing, Unix ms
	FiredBarT int64 `json:"firedBarT"` // bar of the last firing
	FiredAny  bool  `json:"firedAny"`
	Done      bool  `json:"done"` // a once alert that has fired
	Started   bool  `json:"started"`
}

// Result is what one update did.
type Result struct {
	Fire    bool
	Late    bool
	Ignored bool // a replayed, stale or out-of-order update: nothing changed
}

// Step evaluates one update under a policy and returns the next state. It
// does no I/O: the caller stores the state, and any firing, in one
// transaction, so a crash can never fire twice (A2).
func Step(c Condition, p Policy, rearmMs int64, st State, u Update) (State, Result) {
	// Its previous values would be lost to a tick with nothing to compare.
	if u.Unavailable && !u.Closed {
		return st, Result{Ignored: true}
	}
	if !st.Started {
		st.Started, st.Armed = true, true
	}
	if st.Done {
		return st, Result{Ignored: true}
	}
	// Idempotency: a bar already closed takes only a higher revision, which
	// is a correction; its forming ticks and replays are ignored.
	correction := false
	if st.HaveClosed {
		switch {
		case u.T < st.LastClosedT:
			return st, Result{Ignored: true}
		case u.T == st.LastClosedT:
			if !u.Closed || u.Rev <= st.LastClosedRev {
				return st, Result{Ignored: true}
			}
			correction = true
		}
	}
	if p == OncePerBarClose && !u.Closed {
		return st, Result{}
	}
	// prev is the previous evaluated update (domain model §4), which for
	// once_per_bar_close, returning above on forming ticks, is the previous
	// closed bar. A correction re-evaluates its bar from the one before it.
	prev, havePrev := st.PrevTick, st.HavePrevTick
	if correction {
		prev, havePrev = st.BeforeLast, st.HaveBeforeLast
	}
	truth := c.holds(prev, u.Values, havePrev)

	fire := false
	switch p {
	case Once:
		fire = truth
	case OncePerBar, OncePerBarClose:
		fire = truth && (!st.FiredAny || st.FiredBarT != u.T)
	case EveryTime:
		// Re-arming needs the condition to have gone false since the last
		// firing, and rearmMs of wall time; "false right now" alone would miss
		// a false and true again inside the interval. Late bars, evaluated in
		// one go after an outage, count their bar times instead.
		if !truth {
			st.SeenFalse = true
		}
		elapsed := u.Now - st.LastFired
		if u.Late {
			elapsed = u.T - st.FiredBarT
		}
		if !st.Armed && st.SeenFalse && elapsed >= rearmMs {
			st.Armed = true
		}
		fire = truth && st.Armed
	}
	// A correction may fire its bar for the first time, never a second.
	if correction && st.FiredAny && st.FiredBarT == u.T {
		fire = false
	}

	if u.Closed {
		if correction {
			st.LastClosed = u.Values
		} else {
			st.BeforeLast, st.HaveBeforeLast = st.LastClosed, st.HaveLastClosed
			st.LastClosed, st.HaveLastClosed = u.Values, true
		}
		st.LastClosedT, st.LastClosedRev, st.HaveClosed = u.T, u.Rev, true
	}
	if !correction {
		st.PrevTick, st.HavePrevTick = u.Values, true
	}
	if fire {
		st.FiredBarT, st.FiredAny, st.LastFired = u.T, true, u.Now
		switch p {
		case Once:
			st.Done = true
		case EveryTime:
			st.Armed, st.SeenFalse = false, false
		case OncePerBar, OncePerBarClose:
		}
	}
	return st, Result{Fire: fire, Late: fire && u.Late}
}
