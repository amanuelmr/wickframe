// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

const bar = int64(60_000)

var above70 = Condition{Op: CrossesAbove}

// vs are values of A against the level 70.
func vs(a float64) Values { return Values{A: Num(a), B: 70, Upper: NA, Ref: NA} }

func tick(t int64, a float64, now int64) Update { return Update{T: t, Values: vs(a), Now: now} }

func closed(t int64, a float64, now int64) Update {
	return Update{T: t, Values: vs(a), Closed: true, Now: now}
}

// run feeds updates through Step and returns the indexes of those that fired.
func run(c Condition, p Policy, rearm int64, st State, us []Update) (State, []int) {
	var fired []int
	for i, u := range us {
		var r Result
		st, r = Step(c, p, rearm, st, u)
		if r.Fire {
			fired = append(fired, i)
		}
	}
	return st, fired
}

func TestCrossingsCountATouchThenAMoveAndNeverStayingEqual(t *testing.T) {
	for _, c := range []struct {
		name      string
		op        Op
		prev, now float64
		want      bool
	}{
		{"crosses above", CrossesAbove, 69, 71, true},
		{"a touch, then above", CrossesAbove, 70, 70.5, true},
		{"staying equal", CrossesAbove, 70, 70, false},
		{"up to equal", CrossesAbove, 69, 70, false},
		{"already above", CrossesAbove, 71, 72, false},
		{"crosses below", CrossesBelow, 71, 69, true},
		{"either way, up", Crosses, 69, 71, true},
		{"either way, down", Crosses, 71, 69, true},
		{"prev warming up", CrossesAbove, math.NaN(), 71, false},
		{"now warming up", CrossesAbove, 69, math.NaN(), false},
	} {
		if got := (Condition{Op: c.op}).holds(vs(c.prev), vs(c.now), true); got != c.want {
			t.Errorf("%s: %v → %v = %v, want %v", c.name, c.prev, c.now, got, c.want)
		}
	}
}

func TestChannelsAndMoves(t *testing.T) {
	ch := func(a float64) Values { return Values{A: Num(a), B: 100, Upper: 110, Ref: NA} }
	mv := func(a, ref float64) Values { return Values{A: Num(a), B: NA, Upper: NA, Ref: Num(ref)} }
	for _, c := range []struct {
		name      string
		cond      Condition
		prev, now Values
		want      bool
	}{
		{"enters from below", Condition{Op: EntersChannel}, ch(99), ch(100), true},
		{"enters from above", Condition{Op: EntersChannel}, ch(111), ch(109), true},
		{"stays inside", Condition{Op: EntersChannel}, ch(105), ch(106), false},
		{"jumps across", Condition{Op: EntersChannel}, ch(99), ch(111), false},
		{"exits above", Condition{Op: ExitsChannel}, ch(110), ch(110.5), true},
		{"exits below", Condition{Op: ExitsChannel}, ch(100), ch(99.9), true},
		{"stays outside", Condition{Op: ExitsChannel}, ch(99), ch(98), false},
		{"up 5% on the bar back", Condition{Op: MovesUp, Percent: 5}, Values{}, mv(105, 100), true},
		{"up 4.9%", Condition{Op: MovesUp, Percent: 5}, Values{}, mv(104.9, 100), false},
		{"down 5%", Condition{Op: MovesDown, Percent: 5}, Values{}, mv(95, 100), true},
		{"down, asked up", Condition{Op: MovesUp, Percent: 5}, Values{}, mv(95, 100), false},
		{"no bar back yet", Condition{Op: MovesUp, Percent: 5}, Values{}, mv(105, math.NaN()), false},
	} {
		if got := c.cond.holds(c.prev, c.now, true); got != c.want {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEachPolicyFiresWhenItShould(t *testing.T) {
	// Bar 0: 69, 71 (a cross), 69, 72 (another), closing at 72.
	// Bar 1: 69, 71 (a cross), closing at 71.
	seq := []Update{
		tick(0, 69, 1_000), tick(0, 71, 2_000), tick(0, 69, 3_000), tick(0, 72, 4_000), closed(0, 72, 5_000),
		tick(bar, 69, 61_000), tick(bar, 71, 62_000), closed(bar, 71, 63_000),
	}
	for _, c := range []struct {
		name  string
		p     Policy
		rearm int64
		want  []int
	}{
		{"once fires the first cross and is done", Once, 0, []int{1}},
		{"once_per_bar fires once a bar", OncePerBar, 0, []int{1, 6}},
		{"once_per_bar_close compares closes, 72 then 71", OncePerBarClose, 0, nil},
		{"every_time waits out the re-arm interval", EveryTime, 10_000, []int{1, 6}},
		{"every_time with a short interval fires each edge", EveryTime, 1_000, []int{1, 3, 6}},
	} {
		if _, fired := run(above70, c.p, c.rearm, State{}, seq); !slices.Equal(fired, c.want) {
			t.Errorf("%s: fired at %v, want %v", c.name, fired, c.want)
		}
	}
}

func TestOncePerBarCloseFiresOnACrossBetweenCloses(t *testing.T) {
	seq := []Update{closed(0, 69, 1), tick(bar, 75, 2), closed(bar, 71, 3), closed(2*bar, 72, 4)}
	if _, fired := run(above70, OncePerBarClose, 0, State{}, seq); !slices.Equal(fired, []int{2}) {
		t.Errorf("fired at %v, want [2]", fired)
	}
}

func TestEveryTimeOnALevelFiresOnEdgesNotEveryTick(t *testing.T) {
	gt := Condition{Op: GreaterThan}
	seq := []Update{tick(0, 71, 0), tick(0, 72, 20_000), tick(0, 73, 40_000), tick(0, 69, 50_000), tick(0, 71, 70_000)}
	if _, fired := run(gt, EveryTime, 10_000, State{}, seq); !slices.Equal(fired, []int{0, 4}) {
		t.Errorf("fired at %v, want [0 4]", fired)
	}
	// False inside the interval still counts once the interval has passed.
	seq = []Update{tick(0, 71, 0), tick(0, 69, 5_000), tick(0, 71, 15_000)}
	if _, fired := run(gt, EveryTime, 10_000, State{}, seq); !slices.Equal(fired, []int{0, 2}) {
		t.Errorf("fired at %v, want [0 2]", fired)
	}
}

func TestReplayingUpdatesAfterARestartFiresNothingTwice(t *testing.T) {
	seq := []Update{closed(0, 69, 1), closed(bar, 71, 2), closed(2*bar, 72, 3)}
	st, fired := run(above70, OncePerBarClose, 0, State{}, seq[:2])
	if !slices.Equal(fired, []int{1}) {
		t.Fatalf("first pass fired %v", fired)
	}
	// The state is stored as JSON with the firing, then reloaded.
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded State
	if err := json.Unmarshal(b, &reloaded); err != nil {
		t.Fatal(err)
	}
	st, refired := run(above70, OncePerBarClose, 0, reloaded, seq)
	if len(refired) != 0 || st.LastClosedT != 2*bar {
		t.Errorf("replay fired %v and reached %d, want none and %d", refired, st.LastClosedT, 2*bar)
	}
}

func TestACorrectionFiresItsBarAtMostOnce(t *testing.T) {
	st, fired := run(above70, OncePerBarClose, 0, State{}, []Update{closed(0, 69, 1), closed(bar, 71, 2)})
	if !slices.Equal(fired, []int{1}) {
		t.Fatalf("setup fired %v", fired)
	}
	corr := closed(bar, 71.5, 3)
	corr.Rev = 1
	st, r := Step(above70, OncePerBarClose, 0, st, corr)
	if r.Fire {
		t.Error("a correction of a fired bar fired again")
	}
	if _, r = Step(above70, OncePerBarClose, 0, st, corr); !r.Ignored {
		t.Error("a replayed correction was not ignored")
	}

	st, fired = run(above70, OncePerBarClose, 0, State{}, []Update{closed(0, 69, 1), closed(bar, 69.5, 2)})
	if len(fired) != 0 {
		t.Fatalf("setup fired %v", fired)
	}
	corr = closed(bar, 71, 3)
	corr.Rev, corr.Late = 1, true
	if _, r = Step(above70, OncePerBarClose, 0, st, corr); !r.Fire || !r.Late {
		t.Errorf("a correction that crosses for the first time = %+v, want a late firing", r)
	}

	// every_time, re-armed after firing on a tick, does not fire the bar again on its correction.
	st, fired = run(above70, EveryTime, 10_000, State{}, []Update{closed(0, 69, 0), tick(bar, 71, 1_000), tick(bar, 69, 2_000), closed(bar, 69, 20_000)})
	if !slices.Equal(fired, []int{1}) || !st.Armed {
		t.Fatalf("setup fired %v, armed %v", fired, st.Armed)
	}
	corr = closed(bar, 72, 30_000)
	corr.Rev = 1
	if _, r = Step(above70, EveryTime, 10_000, st, corr); r.Fire {
		t.Error("every_time fired a bar again on its correction")
	}
}

func TestStaleUpdatesAreIgnoredAndLateOnesMarked(t *testing.T) {
	st, _ := run(above70, OncePerBar, 0, State{}, []Update{closed(bar, 69, 1)})
	if _, r := Step(above70, OncePerBar, 0, st, tick(bar, 80, 2)); !r.Ignored {
		t.Error("a forming tick for a closed bar was not ignored")
	}
	if _, r := Step(above70, OncePerBar, 0, st, closed(0, 80, 3)); !r.Ignored {
		t.Error("an older bar was not ignored")
	}
	u := closed(2*bar, 72, 4)
	u.Late = true
	if _, r := Step(above70, OncePerBar, 0, st, u); !r.Fire || !r.Late {
		t.Errorf("a backfilled cross = %+v, want a late firing", r)
	}
}

func TestWarmingUpIsNotReadyAndCannotCross(t *testing.T) {
	seq := []Update{
		{T: 0, Values: Values{A: NA, B: 70}, Closed: true},
		{T: bar, Values: vs(75), Closed: true}, // the first value: no prev, so no cross
		{T: 2 * bar, Values: vs(76), Closed: true},
	}
	if _, fired := run(above70, OncePerBarClose, 0, State{}, seq); len(fired) != 0 {
		t.Errorf("fired %v while or after warming up without a cross", fired)
	}
}

func TestNotAvailableValuesRoundTripAsNull(t *testing.T) {
	b, err := json.Marshal(Values{A: 1.5, B: NA, Upper: NA, Ref: NA})
	if err != nil || string(b) != `{"a":1.5,"b":null,"upper":null,"ref":null}` {
		t.Fatalf("Marshal = %s, %v", b, err)
	}
	var v Values
	if err := json.Unmarshal(b, &v); err != nil || v.A != 1.5 || v.B.ok() {
		t.Errorf("Unmarshal = %+v, %v", v, err)
	}
}

func TestATickWithAnOperandUnavailableChangesNothing(t *testing.T) {
	for _, p := range []Policy{OncePerBar, EveryTime} {
		st, _ := Step(above70, p, 10_000, State{}, tick(0, 69, 0))
		after, r := Step(above70, p, 10_000, st, Update{T: 0, Now: 1, Values: Values{A: 69.5, B: NA, Upper: NA, Ref: NA}, Unavailable: true})
		want, _ := json.Marshal(st)
		got, _ := json.Marshal(after)
		if !r.Ignored || string(got) != string(want) {
			t.Errorf("%s: result %+v, state %s; want it ignored, state still %s", p, r, got, want)
		}
	}
}

func TestLateBarsReArmEveryTimeByBarTime(t *testing.T) {
	var st State
	var fired []int64
	for i, a := range []float64{71, 69, 71} { // a minute apart, evaluated in the same instant
		var r Result
		st, r = Step(Condition{Op: GreaterThan}, EveryTime, 10_000, st, Update{T: int64(i) * bar, Closed: true, Now: 5, Values: vs(a), Late: true})
		if r.Fire {
			fired = append(fired, int64(i)*bar)
		}
	}
	if !slices.Equal(fired, []int64{0, 2 * bar}) {
		t.Errorf("fired on bars %v, want 0 and %d: each a minute past a 10 s re-arm", fired, 2*bar)
	}
}
