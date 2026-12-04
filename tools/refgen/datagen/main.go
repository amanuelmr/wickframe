// SPDX-License-Identifier: AGPL-3.0-only

// Command datagen writes the synthetic candle datasets that the indicator
// reference fixtures are computed from, as testdata/indicators/datasets/*.csv.
// Each is a seeded random walk, so the same Go release writes the same files.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const bars = 5000

type bar struct {
	t          int64
	o, h, l, c float64
	v          float64
}

// walk is a geometric random walk with per-bar volatility vol, starting at p.
type walk struct {
	r   *rand.Rand
	p   float64
	vol float64
	t   int64
}

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

func newWalk(seed uint64, p, vol float64) *walk {
	return &walk{r: rand.New(rand.NewPCG(seed, 0)), p: p, vol: vol, t: start}
}

// next returns a bar that opens at the previous close times jump and moves by
// ret, in log terms, scaled by the walk's volatility.
func (w *walk) next(jump, ret float64) bar {
	o := w.p * jump
	c := o * math.Exp(ret*w.vol)
	b := bar{
		t: w.t,
		o: o,
		c: c,
		h: max(o, c) * (1 + w.vol/2*math.Abs(w.r.NormFloat64())),
		l: min(o, c) * (1 - min(0.9, w.vol/2*math.Abs(w.r.NormFloat64()))),
		v: math.Exp(3 + 2*w.r.Float64()),
	}
	w.p = c
	w.t += time.Minute.Milliseconds()
	return b.round()
}

// flat returns a bar whose prices all equal the previous close.
func (w *walk) flat() bar {
	b := bar{t: w.t, o: w.p, h: w.p, l: w.p, c: w.p, v: math.Exp(3 + 2*w.r.Float64())}
	w.t += time.Minute.Milliseconds()
	return b.round()
}

// round keeps 8 significant digits, as a quote would, and 6 of the volume.
// Rounding is monotonic, so the bar stays valid.
func (b bar) round() bar {
	r := func(x float64, digits int) float64 {
		x, _ = strconv.ParseFloat(strconv.FormatFloat(x, 'g', digits, 64), 64)
		return x
	}
	return bar{b.t, r(b.o, 8), r(b.h, 8), r(b.l, 8), r(b.c, 8), r(b.v, 6)}
}

func normal() []bar {
	w := newWalk(1, 100, 0.002)
	out := make([]bar, bars)
	for i := range out {
		out[i] = w.next(1, w.r.NormFloat64())
	}
	return out
}

// flats starts flat, so RSI sees no change at all, and has flat stretches
// longer and shorter than the indicators' windows.
func flats() []bar {
	w := newWalk(2, 50, 0.003)
	out := make([]bar, 0, bars)
	for len(out) < bars {
		switch i := len(out); {
		case i < 300, i >= 1000 && i < 1010, i >= 2000 && i < 2500, i >= 4000 && i < 4040:
			out = append(out, w.flat())
		default:
			out = append(out, w.next(1, w.r.NormFloat64()))
		}
	}
	return out
}

// gaps skips time between some bars, and the price jumps across the skip.
func gaps() []bar {
	w := newWalk(3, 2000, 0.002)
	out := make([]bar, bars)
	for i := range out {
		jump := 1.0
		if i > 0 && w.r.IntN(50) == 0 {
			w.t += int64(1+w.r.IntN(2000)) * time.Minute.Milliseconds()
			jump = math.Exp(0.05 * w.r.NormFloat64())
		}
		out[i] = w.next(jump, w.r.NormFloat64())
	}
	return out
}

// extreme has fat-tailed moves that span many orders of magnitude, from
// 1e-6 to 1e12, which is where running sums lose precision.
func extreme() []bar {
	w := newWalk(4, 1e6, 0.02)
	out := make([]bar, bars)
	for i := range out {
		ret := w.r.NormFloat64()
		if w.r.IntN(100) == 0 {
			ret *= 200
		}
		if p := w.p * math.Exp(ret*w.vol); p > 1e12 || p < 1e-6 {
			ret = -ret
		}
		out[i] = w.next(1, ret)
	}
	return out
}

// tiny is quoted around 1e-8, below any fixed epsilon an implementation
// might compare against.
func tiny() []bar {
	w := newWalk(5, 3e-8, 0.01)
	out := make([]bar, bars)
	for i := range out {
		out[i] = w.next(1, w.r.NormFloat64())
	}
	return out
}

func main() {
	dir := flag.String("out", "../testdata/indicators/datasets", "directory to write the datasets to")
	flag.Parse()
	sets := map[string][]bar{"normal": normal(), "flat": flats(), "gaps": gaps(), "extreme": extreme(), "tiny": tiny()}
	for name, bs := range sets {
		if err := write(filepath.Join(*dir, name+".csv"), bs); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func write(path string, bs []bar) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	g := func(x float64) string { return strconv.FormatFloat(x, 'g', -1, 64) }
	_ = w.Write([]string{"t", "o", "h", "l", "c", "v"})
	for _, b := range bs {
		_ = w.Write([]string{strconv.FormatInt(b.t, 10), g(b.o), g(b.h), g(b.l), g(b.c), g(b.v)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
