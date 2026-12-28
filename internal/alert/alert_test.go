// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var now = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

func valid() Alert {
	return Alert{
		Name: "RSI over 70", Instrument: "binance:BTCUSDT", TF: marketdata.TF1h, Policy: OncePerBarClose,
		Condition: Condition{
			Op: CrossesAbove,
			A:  Operand{Kind: Indicator, Indicator: "rsi", Params: map[string]any{"length": 14}, Output: "rsi"},
			B:  &Operand{Kind: Value, Value: 70},
		},
	}
}

func TestValidAlertsPassAndAreTidied(t *testing.T) {
	a := valid()
	a.Name = "  RSI over 70 "
	a.Rearm = time.Minute
	a.Condition.Upper = &Operand{Kind: Value, Value: 1}
	if err := validate(&a, now); err != nil {
		t.Fatal(err)
	}
	if a.Name != "RSI over 70" || a.Rearm != 0 || a.Condition.Upper != nil {
		t.Errorf("tidied alert = %+v, want the name trimmed and the fields its policy and condition do not use cleared", a)
	}
	ch := valid()
	ch.Condition = Condition{
		Op: EntersChannel, A: Operand{Kind: Price},
		B:     &Operand{Kind: Indicator, Indicator: "bbands", Params: map[string]any{}, Output: "lower"},
		Upper: &Operand{Kind: Indicator, Indicator: "bbands", Params: map[string]any{}, Output: "upper"},
	}
	ch.Policy, ch.Rearm = EveryTime, MinRearm
	if err := validate(&ch, now); err != nil {
		t.Errorf("a channel between Bollinger bands every 10 s = %v", err)
	}
	mv := valid()
	mv.Condition = Condition{Op: MovesDown, A: Operand{Kind: Price}, Percent: 2.5, Bars: 24}
	if err := validate(&mv, now); err != nil {
		t.Errorf("a 2.5%% fall in 24 bars = %v", err)
	}
}

func TestInvalidAlertsNameTheField(t *testing.T) {
	for _, c := range []struct {
		field  string
		change func(*Alert)
	}{
		{"body.name", func(a *Alert) { a.Name = " " }},
		{"body.instrument", func(a *Alert) { a.Instrument = "BTCUSDT" }},
		{"body.policy", func(a *Alert) { a.Policy = "sometimes" }},
		{"body.rearmSeconds", func(a *Alert) { a.Policy, a.Rearm = EveryTime, 9*time.Second }},
		{"body.expiresAt", func(a *Alert) { a.ExpiresAt = now.UnixMilli() }},
		{"body.condition.op", func(a *Alert) { a.Condition.Op = "near" }},
		{"body.condition.b", func(a *Alert) { a.Condition.B = nil }},
		{"body.condition.upper", func(a *Alert) { a.Condition.Op = ExitsChannel }},
		{"body.condition.percent", func(a *Alert) { a.Condition = Condition{Op: MovesUp, A: Operand{Kind: Price}, Bars: 3} }},
		{"body.condition.bars", func(a *Alert) {
			a.Condition = Condition{Op: MovesUp, A: Operand{Kind: Price}, Percent: 1, Bars: MaxBars + 1}
		}},
		{"body.condition.a.kind", func(a *Alert) { a.Condition.A.Kind = "volume" }},
		{"body.condition.a.kind", func(a *Alert) { a.Condition = Condition{Op: MovesUp, A: a.Condition.A, Percent: 1, Bars: 3} }},
		{"body.condition.a.indicator", func(a *Alert) { a.Condition.A.Indicator = "nope" }},
		{"body.condition.a.params", func(a *Alert) { a.Condition.A.Params = map[string]any{"length": -1} }},
		{"body.condition.a.output", func(a *Alert) { a.Condition.A.Output = "macd" }},
	} {
		a := valid()
		c.change(&a)
		var v *ValidationError
		if err := validate(&a, now); !errors.As(err, &v) || v.Field != c.field {
			t.Errorf("want a %s ValidationError, got %v", c.field, err)
		}
	}
}

func TestAShiftedOutputCannotBeAlertedOn(t *testing.T) {
	a := valid()
	a.Condition.A = Operand{Kind: Indicator, Indicator: "ichimoku", Params: map[string]any{}, Output: "spanA"}
	var v *ValidationError
	if err := validate(&a, now); !errors.As(err, &v) || v.Field != "body.condition.a.output" || !strings.Contains(v.Message, "shifted") {
		t.Errorf("Ichimoku's span A = %v, want refused as shifted", err)
	}
}

func TestADrawingSetsWhatTheConditionComparesWith_FRALERT03(t *testing.T) {
	trend := Shape{Tool: "trend_line", Points: []Point{{T: 2000, P: 120}, {T: 1000, P: 110}}}
	c := Condition{Op: Crosses, A: Operand{Kind: Price}}
	if err := c.Draw(trend); err != nil {
		t.Fatal(err)
	}
	if got := []Num{c.B.At(999), c.B.At(1500), c.B.At(3000)}; got[0].ok() || got[1] != 115 || got[2] != 130 {
		t.Errorf("the line is %v at 999, 1500 and 3000, want none, then 115 and 130 on from its earlier anchor", got)
	}
	for _, bad := range []struct {
		op    Op
		shape Shape
	}{
		{EntersChannel, trend},
		{CrossesAbove, Shape{Tool: "rectangle", Points: trend.Points}},
		{CrossesAbove, Shape{Tool: "text", Points: trend.Points[:1]}},
	} {
		c := Condition{Op: bad.op, A: Operand{Kind: Price}}
		var v *ValidationError
		if err := c.Draw(bad.shape); !errors.As(err, &v) || v.Field != "body.condition.drawing" {
			t.Errorf("%s on a %s = %v, want it refused", bad.op, bad.shape.Tool, err)
		}
	}
	a := valid()
	a.Condition.B = &Operand{Kind: Line, Line: []Point{{T: 1000, P: 1}, {T: 1000, P: 2}}}
	if err := validate(&a, now); err == nil {
		t.Error("a vertical line was taken")
	}
}
