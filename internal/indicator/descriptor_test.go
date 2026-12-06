// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
)

func TestBuiltins_FRIND05_DescriptorsAreComplete(t *testing.T) {
	t.Parallel()
	for _, d := range indicator.Builtins.Descriptors() {
		p, err := d.Resolve(nil)
		if err != nil {
			t.Fatalf("%s: the defaults are invalid: %v", d.ID, err)
		}
		if d.Name == "" || d.ShortName == "" || len(d.Outputs) == 0 || d.WarmUp(p) < 0 || d.Version < 1 {
			t.Errorf("%s: incomplete descriptor %+v", d.ID, d)
		}
		if _, err := os.Stat(filepath.Join("../..", d.Reference.Doc)); err != nil {
			t.Errorf("%s: no formula page: %v", d.ID, err)
		}
	}
}

func TestResolveChecksParamsAndFillsDefaults(t *testing.T) {
	t.Parallel()
	d, _ := indicator.Builtins.Lookup("sma")
	p, err := d.Resolve(map[string]any{"length": 21.0, "source": "hl2"})
	if err != nil || p.Int("length") != 21 || p.Source("source") != indicator.SourceHL2 {
		t.Fatalf("Resolve = %v, %v", p, err)
	}
	if p, err := d.Resolve(nil); err != nil || p.Int("length") != 9 || p.Source("source") != indicator.SourceClose {
		t.Fatalf("Resolve(nil) = %v, %v", p, err)
	}
	for _, bad := range []map[string]any{
		{"length": 0},
		{"length": 1001},
		{"length": 14.5},
		{"length": "14"},
		{"source": "volume"},
		{"period": 14},
	} {
		_, err := d.Resolve(bad)
		var pe *indicator.ParamError
		if !errors.Is(err, indicator.ErrParams) || !errors.As(err, &pe) || bad[pe.Param] == nil {
			t.Errorf("Resolve(%v) = %v, want ErrParams naming the param", bad, err)
		}
	}
}

func TestResolveTakesANumberWithinBounds(t *testing.T) {
	t.Parallel()
	d := indicator.Descriptor{Params: []indicator.Param{
		{ID: "mult", Title: "Multiplier", Kind: indicator.ParamNumber, Default: 2.0, Min: 0.1, Max: 10},
	}}
	for in, want := range map[any]float64{2.5: 2.5, 3: 3, 0.1: 0.1} {
		if p, err := d.Resolve(map[string]any{"mult": in}); err != nil || p.Float("mult") != want {
			t.Errorf("Resolve(%v) = %v, %v", in, p, err)
		}
	}
	if p, err := d.Resolve(nil); err != nil || p.Float("mult") != 2 {
		t.Errorf("Resolve(nil) = %v, %v", p, err)
	}
	for _, bad := range []any{0.05, 10.5, "2"} {
		if _, err := d.Resolve(map[string]any{"mult": bad}); !errors.Is(err, indicator.ErrParams) {
			t.Errorf("Resolve(%v) = %v, want ErrParams", bad, err)
		}
	}
	got, err := json.Marshal(d.ParamsSchema())
	if want := `{"additionalProperties":false,"properties":{` +
		`"mult":{"default":2,"maximum":10,"minimum":0.1,"title":"Multiplier","type":"number"}},"type":"object"}`; err != nil || string(got) != want {
		t.Errorf("schema\n got %s\nwant %s", got, want)
	}
}

func TestNewRejectsAnUnknownIndicator(t *testing.T) {
	t.Parallel()
	if _, err := indicator.Builtins.New("nope", nil); !errors.Is(err, indicator.ErrUnknown) {
		t.Fatalf("New = %v, want ErrUnknown", err)
	}
}

func TestParamsSchema(t *testing.T) {
	t.Parallel()
	d, _ := indicator.Builtins.Lookup("sma")
	got, err := json.Marshal(d.ParamsSchema())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"additionalProperties":false,"properties":{` +
		`"length":{"default":9,"maximum":1000,"minimum":1,"title":"Length","type":"integer"},` +
		`"source":{"default":"close","enum":["close","open","high","low","hl2","hlc3","ohlc4"],"title":"Source","type":"string"}},` +
		`"type":"object"}`
	if string(got) != want {
		t.Fatalf("schema\n got %s\nwant %s", got, want)
	}
}

func TestRestoreRejectsASnapshotOfAnotherIndicator(t *testing.T) {
	t.Parallel()
	mk := func(id string, params map[string]any) indicator.Indicator {
		ind, err := indicator.Builtins.New(id, params)
		if err != nil {
			t.Fatal(err)
		}
		return ind
	}
	for _, c := range []struct{ from, to indicator.Indicator }{
		{mk("sma", map[string]any{"length": 10}), mk("sma", map[string]any{"length": 20})},
		{mk("sma", map[string]any{"source": "open"}), mk("sma", nil)},
		{mk("ema", nil), mk("rsi", nil)},
		{mk("rsi", nil), mk("sma", nil)},
	} {
		if err := c.to.Restore(c.from.Snapshot()); !errors.Is(err, indicator.ErrState) {
			t.Errorf("Restore = %v, want ErrState", err)
		}
	}
}
