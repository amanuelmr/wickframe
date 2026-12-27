// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"
	"time"

	talib "ta-lib.github.io/go"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// params is one reference case, as the indicator's descriptor names them.
type params = map[string]any

// talibRef computes an indicator's expected outputs, by output id, with
// TA-Lib.
type talibRef struct {
	cases []params
	fn    func(p params, s series) map[string][]float64
}

// talibRefs are the indicators whose reference is TA-Lib, called here; the
// rest are formulas written out in tools/refgen/refgen.py.
var talibRefs = map[string]talibRef{
	"sma": {lengths(1, "hlc3"), func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"sma": perWindow(len(x), func(c *talib.Core, i int, out []float64) (talib.OutRange, error) {
			return c.SMA(i, i, x, n, out)
		})}
	}},
	"wma": {lengths(1, "hlc3"), func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"wma": perWindow(len(x), func(c *talib.Core, i int, out []float64) (talib.OutRange, error) {
			return c.WMA(i, i, x, n, out)
		})}
	}},
	"vwma": {lengths(1, "hlc3"), func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"vwma": perWindow(len(x), func(c *talib.Core, i int, out []float64) (talib.OutRange, error) {
			return c.VWMA(i, i, x, s.v, n, out)
		})}
	}},
	"ema": {lengths(2, "ohlc4"), func(p params, s series) map[string][]float64 {
		return map[string][]float64{"ema": ema(s.source(p), pi(p, "length"))}
	}},
	"dema": {lengths(2, "ohlc4"), func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"dema": call1(len(x), func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.DEMA(0, len(x)-1, x, n, out)
		})}
	}},
	"tema": {lengths(2, "ohlc4"), func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"tema": call1(len(x), func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.TEMA(0, len(x)-1, x, n, out)
		})}
	}},
	// 200 rather than a length whose √ TA-Lib would round differently: see
	// TestHMA_RoundsTheSquareRootToNearest.
	"hma": {[]params{{"length": 2, "source": "close"}, {"length": 9, "source": "close"}, {"length": 200, "source": "hlc3"}}, func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"hma": perWindow(len(x), func(c *talib.Core, i int, out []float64) (talib.OutRange, error) {
			return c.HMA(i, i, x, n, out)
		})}
	}},
	"rsi": {[]params{{"length": 2, "source": "close"}, {"length": 14, "source": "close"}, {"length": 100, "source": "hl2"}}, func(p params, s series) map[string][]float64 {
		x, n := s.source(p), pi(p, "length")
		return map[string][]float64{"rsi": call1(len(x), func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.RSI(0, len(x)-1, x, n, out)
		})}
	}},
	"bbands": {[]params{{"length": 2, "mult": 1, "source": "close"}, {"length": 20, "mult": 2, "source": "close"}, {"length": 200, "mult": 2.5, "source": "hlc3"}}, func(p params, s series) map[string][]float64 {
		x, n, k := s.source(p), pi(p, "length"), pf(p, "mult")
		bands := talibWindows(len(x), 3, func(c *talib.Core, i int, out ...[]float64) (talib.OutRange, error) {
			return c.BBANDS(i, i, x, n, k, k, talib.MATypeSMA, out[0], out[1], out[2])
		})
		return map[string][]float64{"upper": bands[0], "middle": bands[1], "lower": bands[2]}
	}},
	"atr": {[]params{{"length": 1}, {"length": 14}, {"length": 100}}, func(p params, s series) map[string][]float64 {
		return map[string][]float64{"atr": s.atr(pi(p, "length"))}
	}},
	// EMA ± mult·ATR from TA-Lib's EMA and ATR: see
	// TestKeltner_SeedsItsEMAFromTheFirstPrices for why not TA-Lib's KC.
	"keltner": {[]params{{"length": 2, "atrLength": 14, "mult": 1, "source": "close"}, {"length": 20, "atrLength": 10, "mult": 2, "source": "close"}, {"length": 200, "atrLength": 50, "mult": 1.5, "source": "hlc3"}}, func(p params, s series) map[string][]float64 {
		middle, atr, k := ema(s.source(p), pi(p, "length")), s.atr(pi(p, "atrLength")), pf(p, "mult")
		upper, lower := nans(len(middle)), nans(len(middle))
		for i := range middle {
			if math.IsNaN(atr[i]) {
				middle[i] = math.NaN()
			}
			upper[i], lower[i] = middle[i]+k*atr[i], middle[i]-k*atr[i]
		}
		return map[string][]float64{"upper": upper, "middle": middle, "lower": lower}
	}},
	"donchian": {[]params{{"length": 2}, {"length": 20}, {"length": 200}}, func(p params, s series) map[string][]float64 {
		n := len(s.c)
		o := talibCall(n, 3, func(c *talib.Core, out ...[]float64) (talib.OutRange, error) {
			return c.DONCHIAN(0, n-1, s.h, s.l, pi(p, "length"), out[0], out[1], out[2])
		})
		return map[string][]float64{"upper": o[0], "middle": o[1], "lower": o[2]}
	}},
	// The MACD line from two EMAs and the signal line as the EMA of it from
	// its first value, not TA-Lib's MACD, which seeds its fast EMA later (see
	// the formula page).
	"macd": {[]params{{"fast": 2, "slow": 3, "signal": 2, "source": "close"}, {"fast": 12, "slow": 26, "signal": 9, "source": "close"}, {"fast": 50, "slow": 20, "signal": 30, "source": "hlc3"}}, func(p params, s series) map[string][]float64 {
		x := s.source(p)
		line, slow := ema(x, pi(p, "fast")), ema(x, pi(p, "slow"))
		for i := range line {
			line[i] -= slow[i]
		}
		first := leadingNaN(line)
		signal := append(nans(first), ema(line[first:], pi(p, "signal"))...)
		hist := make([]float64, len(line))
		for i := range hist {
			hist[i] = line[i] - signal[i]
		}
		return map[string][]float64{"macd": line, "signal": signal, "histogram": hist}
	}},
	// TA-Lib leaves %K empty until %D has a value, so %K comes from a run
	// with a %D smoothing of 1.
	"stoch": {[]params{{"length": 1, "smoothK": 1, "smoothD": 1}, {"length": 14, "smoothK": 1, "smoothD": 3}, {"length": 50, "smoothK": 3, "smoothD": 5}}, func(p params, s series) map[string][]float64 {
		n := len(s.c)
		run := func(d int) [][]float64 {
			return talibCall(n, 2, func(c *talib.Core, out ...[]float64) (talib.OutRange, error) {
				return c.STOCH(0, n-1, s.h, s.l, s.c, pi(p, "length"), pi(p, "smoothK"), talib.MATypeSMA, d, talib.MATypeSMA, out[0], out[1])
			})
		}
		return map[string][]float64{"k": run(1)[0], "d": run(pi(p, "smoothD"))[1]}
	}},
	"cci": {[]params{{"length": 2}, {"length": 20}, {"length": 200}}, func(p params, s series) map[string][]float64 {
		n := len(s.c)
		return map[string][]float64{"cci": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.CCI(0, n-1, s.h, s.l, s.c, pi(p, "length"), out)
		})}
	}},
	"willr": {[]params{{"length": 2}, {"length": 14}, {"length": 200}}, func(p params, s series) map[string][]float64 {
		n := len(s.c)
		return map[string][]float64{"r": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.WILLR(0, n-1, s.h, s.l, s.c, pi(p, "length"), out)
		})}
	}},
	"adx": {[]params{{"length": 2}, {"length": 14}, {"length": 100}}, func(p params, s series) map[string][]float64 {
		n, l := len(s.c), pi(p, "length")
		return map[string][]float64{
			"adx": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
				return c.ADX(0, n-1, s.h, s.l, s.c, l, out)
			}),
			"plusDI": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
				return c.PLUS_DI(0, n-1, s.h, s.l, s.c, l, out)
			}),
			"minusDI": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
				return c.MINUS_DI(0, n-1, s.h, s.l, s.c, l, out)
			}),
		}
	}},
	"sar": {[]params{{"acceleration": 0.02, "maximum": 0.2}, {"acceleration": 0.01, "maximum": 0.1}, {"acceleration": 0.3, "maximum": 0.2}}, func(p params, s series) map[string][]float64 {
		n := len(s.c)
		return map[string][]float64{"sar": call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.SAR(0, n-1, s.h, s.l, pf(p, "acceleration"), pf(p, "maximum"), out)
		})}
	}},
	"volume": {[]params{{"length": 1}, {"length": 20}, {"length": 200}}, func(p params, s series) map[string][]float64 {
		n := pi(p, "length")
		return map[string][]float64{"volume": s.v, "ma": perWindow(len(s.v), func(c *talib.Core, i int, out []float64) (talib.OutRange, error) {
			return c.SMA(i, i, s.v, n, out)
		})}
	}},
	// TA-Lib's OBV over each anchor period, less the period's first volume:
	// TA-Lib starts its total there, the anchored OBV at 0.
	"obv": {[]params{{"anchor": "session"}, {"anchor": "week"}, {"anchor": "month"}}, func(p params, s series) map[string][]float64 {
		return map[string][]float64{"obv": s.perPeriod(p, func(i, j int) []float64 {
			obv := call1(j-i, func(c *talib.Core, out []float64) (talib.OutRange, error) {
				return c.OBV(0, j-i-1, s.c[i:j], s.v[i:j], out)
			})
			for k := range obv {
				obv[k] -= s.v[i]
			}
			return obv
		})}
	}},
	// TA-Lib's VWAP over each anchor period. It weights the typical price,
	// so the source goes in as high, low and close.
	"vwap": {[]params{{"anchor": "session", "source": "hlc3"}, {"anchor": "session", "source": "close"}, {"anchor": "week", "source": "ohlc4"}}, func(p params, s series) map[string][]float64 {
		x := s.source(p)
		return map[string][]float64{"vwap": s.perPeriod(p, func(i, j int) []float64 {
			return call1(j-i, func(c *talib.Core, out []float64) (talib.OutRange, error) {
				return c.VWAP(0, j-i-1, x[i:j], x[i:j], x[i:j], s.v[i:j], out)
			})
		})}
	}},
}

// lengths is the usual three cases: short, 20, and 200 on another source.
func lengths(short int, source string) []params {
	return []params{{"length": short, "source": "close"}, {"length": 20, "source": "close"}, {"length": 200, "source": source}}
}

// series holds a dataset's columns as TA-Lib takes them.
type series struct {
	t             []int64
	o, h, l, c, v []float64
}

func columns(bars []marketdata.Candle) series {
	s := series{t: make([]int64, len(bars))}
	for _, p := range []*[]float64{&s.o, &s.h, &s.l, &s.c, &s.v} {
		*p = make([]float64, len(bars))
	}
	for i, b := range bars {
		s.t[i], s.o[i], s.h[i], s.l[i], s.c[i], s.v[i] = b.T, b.O, b.H, b.L, b.C, b.V
	}
	return s
}

func (s series) source(p params) []float64 {
	n := len(s.c)
	switch p["source"] {
	case "open":
		return s.o
	case "high":
		return s.h
	case "low":
		return s.l
	case "hl2":
		return call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) { return c.MEDPRICE(0, n-1, s.h, s.l, out) })
	case "hlc3":
		return call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.TYPPRICE(0, n-1, s.h, s.l, s.c, out)
		})
	case "ohlc4":
		return call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.AVGPRICE(0, n-1, s.o, s.h, s.l, s.c, out)
		})
	}
	return s.c
}

func (s series) atr(length int) []float64 {
	n := len(s.c)
	return call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) {
		return c.ATR(0, n-1, s.h, s.l, s.c, length, out)
	})
}

func ema(x []float64, length int) []float64 {
	return call1(len(x), func(c *talib.Core, out []float64) (talib.OutRange, error) { return c.EMA(0, len(x)-1, x, length, out) })
}

// perPeriod joins fn's outputs over each run of bars [i, j) in one anchor
// period: a UTC day, ISO week or month.
func (s series) perPeriod(p params, fn func(i, j int) []float64) []float64 {
	period := func(ms int64) int64 {
		days := ms / 86_400_000
		switch p["anchor"] {
		case "session":
			return days
		case "week":
			return (days + 3) / 7 // 1970-01-01 was a Thursday
		}
		t := time.UnixMilli(ms).UTC()
		return int64(t.Year()*12 + int(t.Month()))
	}
	res := make([]float64, 0, len(s.t))
	for i := 0; i < len(s.t); {
		j := i + 1
		for j < len(s.t) && period(s.t[j]) == period(s.t[i]) {
			j++
		}
		res = append(res, fn(i, j)...)
		i = j
	}
	return res
}

// talibCall runs a TA-Lib function over n bars with every unstable period 0,
// so the EMA and Wilder seeds are the simple averages of 06 §3.1. It returns
// the outs outputs with NaN where TA-Lib wrote nothing.
func talibCall(n, outs int, call func(c *talib.Core, out ...[]float64) (talib.OutRange, error)) [][]float64 {
	core := talib.NewCore()
	if err := core.SetUnstablePeriod(talib.FuncUnstIdALL, 0); err != nil {
		panic(err)
	}
	raw := make([][]float64, outs)
	for i := range raw {
		raw[i] = make([]float64, n)
	}
	r, err := call(core, raw...)
	if err != nil {
		panic(err)
	}
	res := make([][]float64, outs)
	for i := range res {
		res[i] = nans(n)
		copy(res[i][r.BegIdx:], raw[i][:r.NBElement])
	}
	return res
}

func call1(n int, call func(c *talib.Core, out []float64) (talib.OutRange, error)) []float64 {
	return talibCall(n, 1, func(c *talib.Core, out ...[]float64) (talib.OutRange, error) { return call(c, out[0]) })[0]
}

// talibWindows calls TA-Lib for each bar i alone, as the range [i, i]:
// TA-Lib's running sums keep the rounding error of values that have left the
// window, up to 4e-5 relative on the extreme dataset.
func talibWindows(n, outs int, call func(c *talib.Core, i int, out ...[]float64) (talib.OutRange, error)) [][]float64 {
	core := talib.NewCore()
	res, out := make([][]float64, outs), make([][]float64, outs)
	for k := range res {
		res[k], out[k] = nans(n), make([]float64, 1)
	}
	for i := range n {
		r, err := call(core, i, out...)
		if err != nil {
			panic(err)
		}
		for k := range res {
			if r.NBElement == 1 {
				res[k][i] = out[k][0]
			}
		}
	}
	return res
}

func perWindow(n int, call func(c *talib.Core, i int, out []float64) (talib.OutRange, error)) []float64 {
	return talibWindows(n, 1, func(c *talib.Core, i int, out ...[]float64) (talib.OutRange, error) { return call(c, i, out[0]) })[0]
}

func pi(p params, k string) int { return p[k].(int) }

func pf(p params, k string) float64 {
	if n, ok := p[k].(int); ok {
		return float64(n)
	}
	return p[k].(float64)
}

func nans(n int) []float64 {
	x := make([]float64, n)
	for i := range x {
		x[i] = math.NaN()
	}
	return x
}

// closes runs the indicator over the normal dataset and returns output k.
func closes(t *testing.T, id string, p params, k int) []float64 {
	t.Helper()
	ind, err := indicator.Builtins.New(id, p)
	if err != nil {
		t.Fatal(err)
	}
	bars := dataset(t, "normal")
	res := make([]float64, len(bars))
	for i, b := range bars {
		res[i] = ind.Close(b)[k]
	}
	return res
}

// TA-Lib's KC starts its EMA of the typical price at the channel's first
// bar, once the ATR has a value; the middle line here starts it at bar
// length − 1, as the EMA indicator does (06 §3.1).
func TestKeltner_SeedsItsEMAFromTheFirstPrices(t *testing.T) {
	t.Parallel()
	s := columns(dataset(t, "normal"))
	n, length, atrLength := len(s.c), 2, 14
	kc := talibCall(n, 3, func(c *talib.Core, out ...[]float64) (talib.OutRange, error) {
		return c.KC(0, n-1, s.h, s.l, s.c, length, atrLength, 1, out[0], out[1], out[2])
	})[1]
	tp := s.source(params{"source": "hlc3"})
	late, ours := ema(tp[atrLength-length+1:], length), closes(t, "keltner", params{"length": length, "atrLength": atrLength, "mult": 1, "source": "hlc3"}, 1)
	full := ema(tp, length)
	for i := atrLength; i < n; i++ {
		if kc[i] != late[i-(atrLength-length+1)] {
			t.Fatalf("bar %d: KC middle %v, EMA from bar %d %v", i, kc[i], atrLength-length+1, late[i-(atrLength-length+1)])
		}
		if !within(ours[i], full[i], s.c[i]) {
			t.Fatalf("bar %d: middle %v, EMA from the first prices %v", i, ours[i], full[i])
		}
	}
	if kc[atrLength] == ours[atrLength] {
		t.Fatal("the seeds agree, so the reference could be TA-Lib's KC")
	}
}

// TA-Lib's HMA rounds √length down; Wickframe's rounds it to the nearest
// integer (the formula page), which for 220 smooths over 15 bars, not 14.
func TestHMA_RoundsTheSquareRootToNearest(t *testing.T) {
	t.Parallel()
	s := columns(dataset(t, "normal"))
	n := len(s.c)
	wma := func(x []float64, length int) []float64 {
		first := leadingNaN(x)
		return append(nans(first), call1(n-first, func(c *talib.Core, out []float64) (talib.OutRange, error) {
			return c.WMA(0, n-first-1, x[first:], length, out)
		})...)
	}
	half, long := wma(s.c, 110), wma(s.c, 220)
	for i := range half {
		half[i] = 2*half[i] - long[i]
	}
	want, ours := wma(half, 15), closes(t, "hma", params{"length": 220}, 0)
	talibHMA := call1(n, func(c *talib.Core, out []float64) (talib.OutRange, error) { return c.HMA(0, n-1, s.c, 220, out) })
	if leadingNaN(talibHMA) != 219+13 || leadingNaN(ours) != 219+14 {
		t.Fatalf("warm-ups: TA-Lib's HMA %d, ours %d", leadingNaN(talibHMA), leadingNaN(ours))
	}
	for i := 219 + 14; i < n; i++ {
		if !within(ours[i], want[i], s.c[i]) {
			t.Fatalf("bar %d: %v, WMA(2·WMA(110) − WMA(220), 15) %v", i, ours[i], want[i])
		}
	}
}

// TA-Lib's ICHIMOKU starts every line at the longest window's first value
// and takes no window under 2; each line here starts at its own, unshifted.
// Where both have a value they agree.
func TestIchimoku_MatchesTALibWhereBothHaveAValue(t *testing.T) {
	t.Parallel()
	s := columns(dataset(t, "normal"))
	n := len(s.c)
	p := params{"conversion": 9, "base": 26, "spanB": 52, "displacement": 26}
	ref := talibCall(n, 4, func(c *talib.Core, out ...[]float64) (talib.OutRange, error) {
		return c.ICHIMOKU(0, n-1, s.h, s.l, 9, 26, 52, out[0], out[1], out[2], out[3])
	})
	for k, want := range ref {
		ours := closes(t, "ichimoku", p, k)
		if leadingNaN(ours) >= leadingNaN(want) && k != 3 {
			t.Fatalf("output %d starts at bar %d, TA-Lib's at %d", k, leadingNaN(ours), leadingNaN(want))
		}
		for i := leadingNaN(want); i < n; i++ {
			if ours[i] != want[i] {
				t.Fatalf("output %d bar %d: %v, TA-Lib %v", k, i, ours[i], want[i])
			}
		}
	}
}
