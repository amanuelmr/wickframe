// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/indicatortest"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

const fixtures = "../../testdata/indicators"

var datasetNames = []string{"normal", "flat", "gaps", "extreme", "tiny"}

// reference is one column of an expected-output fixture.
type reference struct {
	params map[string]any
	output int // index into the descriptor's outputs
	values []float64
}

func TestBuiltins_FRIND02_MatchTheirReference(t *testing.T) {
	t.Parallel()
	for _, d := range indicator.Builtins.Descriptors() {
		t.Run(d.ID, func(t *testing.T) {
			t.Parallel()
			worst := 0.0
			for _, ds := range datasetNames {
				bars := dataset(t, ds)
				// The warm-up is the leading values missing from the output with the most.
				lead := map[string]int{}
				for _, ref := range references(t, d, ds) {
					q := fmt.Sprint(ref.params)
					lead[q] = max(lead[q], leadingNaN(ref.values))
				}
				for _, ref := range references(t, d, ds) {
					ind, err := indicator.Builtins.New(d.ID, ref.params)
					if err != nil {
						t.Fatal(err)
					}
					p, _ := d.Resolve(ref.params)
					if want := lead[fmt.Sprint(ref.params)]; ind.WarmUp() != want || d.WarmUp(p) != want {
						t.Fatalf("%s %v: WarmUp() = %d and the descriptor's %d, the reference's longest run of leading missing values is %d",
							ds, ref.params, ind.WarmUp(), d.WarmUp(p), want)
					}
					for i, b := range bars {
						got, want := ind.Close(b)[ref.output], ref.values[i]
						if math.IsNaN(got) != math.IsNaN(want) {
							t.Fatalf("%s %v bar %d: got %v, reference %v", ds, ref.params, i, got, want)
						}
						if math.IsNaN(want) {
							continue
						}
						scale := toleranceScale(d, b)
						if !within(got, want, scale) {
							t.Fatalf("%s %v bar %d: got %.17g, reference %.17g", ds, ref.params, i, got, want)
						}
						worst = max(worst, math.Abs(got-want)/max(scale, math.Abs(want)))
					}
				}
			}
			t.Logf("largest relative error against the reference: %.3g", worst)
		})
	}
}

func TestBuiltins_FRIND04_PathEquivalence(t *testing.T) {
	t.Parallel()
	for _, d := range indicator.Builtins.Descriptors() {
		for _, ds := range datasetNames {
			t.Run(d.ID+"/"+ds, func(t *testing.T) {
				t.Parallel()
				bars := dataset(t, ds)
				for _, ref := range references(t, d, ds) {
					if ref.output != 0 {
						continue
					}
					indicatortest.PathEquivalence(t, func() indicator.Indicator {
						ind, err := indicator.Builtins.New(d.ID, ref.params)
						if err != nil {
							t.Fatal(err)
						}
						return ind
					}, bars)
				}
			})
		}
	}
}

// dataset reads testdata/indicators/datasets/<name>.csv.
func dataset(t testing.TB, name string) []marketdata.Candle {
	t.Helper()
	rows := readCSV(t, filepath.Join(fixtures, "datasets", name+".csv"))
	bars := make([]marketdata.Candle, len(rows)-1)
	for i, r := range rows[1:] {
		f := make([]float64, 5)
		for j := range f {
			f[j] = parseFloat(t, r[j+1])
		}
		ts, err := strconv.ParseInt(r[0], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		bars[i] = marketdata.Candle{TF: marketdata.TF1m, T: ts, O: f[0], H: f[1], L: f[2], C: f[3], V: f[4]}
	}
	return bars
}

// references computes the indicator's expected outputs with TA-Lib, or for an
// indicator not in talibRefs reads testdata/indicators/expected/<id>/<dataset>.csv,
// where each column is headed "<params as a query string>/<output id>".
func references(t *testing.T, d indicator.Descriptor, ds string) []reference {
	t.Helper()
	if r, ok := talibRefs[d.ID]; ok {
		s := columns(dataset(t, ds))
		refs := make([]reference, 0, len(r.cases)*len(d.Outputs))
		for _, p := range r.cases {
			outs := r.fn(p, s)
			for k, o := range d.Outputs {
				if outs[o.ID] == nil {
					t.Fatalf("%s %v: no reference for output %q", d.ID, p, o.ID)
				}
				refs = append(refs, reference{params: p, output: k, values: outs[o.ID]})
			}
		}
		return refs
	}
	rows := readCSV(t, filepath.Join(fixtures, "expected", d.ID, ds+".csv"))
	refs := make([]reference, len(rows[0]))
	for j, h := range rows[0] {
		query, out, _ := strings.Cut(h, "/")
		q, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		params := make(map[string]any, len(q))
		for k, v := range q {
			if n, err := strconv.Atoi(v[0]); err == nil {
				params[k] = n
			} else if f, err := strconv.ParseFloat(v[0], 64); err == nil {
				params[k] = f
			} else {
				params[k] = v[0]
			}
		}
		refs[j] = reference{params: params, output: -1, values: make([]float64, len(rows)-1)}
		for k, o := range d.Outputs {
			if o.ID == out {
				refs[j].output = k
			}
		}
		if refs[j].output < 0 {
			t.Fatalf("%s %s: %s has no output %q", ds, h, d.ID, out)
		}
		for i, r := range rows[1:] {
			refs[j].values[i] = math.NaN()
			if r[j] != "" {
				refs[j].values[i] = parseFloat(t, r[j])
			}
		}
	}
	return refs
}

func readCSV(t testing.TB, path string) [][]string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a fixture path
	if err != nil {
		t.Fatal(err)
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.Comment = '#'
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return rows
}

func parseFloat(t testing.TB, s string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestTolerance_RejectsSmallRelativeErrorOnSmallPrices(t *testing.T) {
	t.Parallel()
	for _, ds := range []string{"tiny", "extreme"} {
		for _, b := range dataset(t, ds) {
			scale := toleranceScale(indicator.Descriptor{}, b)
			if !within(b.C, b.C, scale) || within(b.C*(1+1e-6), b.C, scale) {
				t.Fatalf("%s close %g: a 1e-6 relative error must fail and an exact value must pass", ds, b.C)
			}
		}
	}
}

// within is the tolerance of 06-indicators §6 item 2.
func within(got, want, scale float64) bool {
	return math.Abs(got-want) <= 1e-9*max(scale, math.Abs(want))
}

// toleranceScale is the s of 06-indicators §6 item 2.
func toleranceScale(d indicator.Descriptor, b marketdata.Candle) float64 {
	if d.Range != nil {
		return 1
	}
	return math.Abs(b.C)
}

func leadingNaN(x []float64) int {
	for i, v := range x {
		if !math.IsNaN(v) {
			return i
		}
	}
	return len(x)
}
