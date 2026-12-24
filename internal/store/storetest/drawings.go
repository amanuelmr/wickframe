// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// TestDrawings runs the DrawingRepository contract. newStore must return an
// empty, migrated store each time it is called.
func TestDrawings(t *testing.T, newStore func(t *testing.T) workspace.Repository) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0+1))
	// Each owner's layout, which the drawings below are on.
	layouts := map[id.ID]id.ID{owner: id.New(time.UnixMilli(T0 + 2)), stranger: id.New(time.UnixMilli(T0 + 3))}
	newRepo := func(t *testing.T) workspace.Repository {
		t.Helper()
		repo := newStore(t)
		for who, l := range layouts {
			if err := repo.CreateLayout(t.Context(), who, layoutNamed(l, "Main"), nil); err != nil {
				t.Fatal(err)
			}
		}
		return repo
	}
	const btc, eth = "binance:BTCUSDT", "binance:ETHUSDT"
	n := int64(0)
	drawing := func(instrument string, z int32) workspace.Drawing {
		n++
		return workspace.Drawing{
			ID: id.New(time.UnixMilli(T0 + n)), Instrument: instrument, Tool: workspace.TrendLine,
			Anchors: []workspace.Anchor{{T: T0, P: 100}, {T: T0 + 3_600_000, P: 105.5}},
			Style:   workspace.Style{Color: "ink", Width: 2}, V: 1, Z: z, Version: 1, UpdatedAt: T0,
		}
	}
	apply := func(t *testing.T, repo workspace.DrawingRepository, who id.ID, cs ...workspace.Change) error {
		t.Helper()
		return repo.ApplyDrawings(t.Context(), who, layouts[who], cs)
	}
	create := func(d workspace.Drawing) workspace.Change { return workspace.Change{Drawing: d} }
	check := func(t *testing.T, repo workspace.DrawingRepository, who id.ID, instrument string, want ...workspace.Drawing) {
		t.Helper()
		got, err := repo.Drawings(t.Context(), who, layouts[who], instrument)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("drawings differ (-want +got):\n%s", diff)
		}
	}

	t.Run("round trips every field and lists by z, per owner and instrument, or every instrument", func(t *testing.T) {
		repo := newRepo(t)
		top, bottom, other, theirs := drawing(btc, 2), drawing(btc, 1), drawing(eth, 0), drawing(btc, 0)
		top.Tool, top.Anchors = workspace.FibRetracement, []workspace.Anchor{{T: -1, P: 1e-8}, {T: math.MaxInt64, P: math.MaxFloat64}}
		top.Style = workspace.Style{Color: "series-3", Width: 4, Dash: true, Levels: []float64{0, 0.236, 0.382, 0.5, 0.618, 0.786, 1}}
		top.Text, top.Locked, top.Hidden = "<b>not html</b> ✓", true, true
		if err := apply(t, repo, owner, create(top), create(bottom), create(other)); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, repo, stranger, create(theirs)); err != nil {
			t.Fatal(err)
		}
		check(t, repo, owner, btc, bottom, top)
		check(t, repo, owner, eth, other)
		check(t, repo, stranger, btc, theirs)
		check(t, repo, owner, "", bottom, top, other)
	})

	t.Run("updates and deletes only the version stored", func(t *testing.T) {
		repo := newRepo(t)
		d := drawing(btc, 0)
		if err := apply(t, repo, owner, create(d)); err != nil {
			t.Fatal(err)
		}
		moved := d
		moved.Anchors = []workspace.Anchor{{T: T0 + 60_000, P: 99}, {T: T0 + 120_000, P: 98}}
		moved.Version = 2
		if err := apply(t, repo, owner, workspace.Change{Drawing: moved, Version: 1}); err != nil {
			t.Fatal(err)
		}
		check(t, repo, owner, btc, moved)
		for name, c := range map[string]workspace.Change{
			"stale update": {Drawing: d, Version: 1},
			"stale delete": {Drawing: d, Delete: true, Version: 1},
			"create again": {Drawing: d},
		} {
			if err := apply(t, repo, owner, c); !errors.Is(err, workspace.ErrVersionMismatch) {
				t.Errorf("%s: err = %v, want ErrVersionMismatch", name, err)
			}
		}
		if err := apply(t, repo, owner, workspace.Change{Drawing: moved, Delete: true, Version: 2}); err != nil {
			t.Fatal(err)
		}
		check(t, repo, owner, btc)
	})

	t.Run("makes no change of a batch with a stale one", func(t *testing.T) {
		repo := newRepo(t)
		kept := drawing(btc, 0)
		if err := apply(t, repo, owner, create(kept)); err != nil {
			t.Fatal(err)
		}
		err := apply(t, repo, owner, create(drawing(btc, 1)), workspace.Change{Drawing: kept, Delete: true, Version: 7})
		if !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Fatalf("err = %v, want ErrVersionMismatch", err)
		}
		check(t, repo, owner, btc, kept)
	})

	t.Run("does not let another owner change or delete a drawing", func(t *testing.T) {
		repo := newRepo(t)
		d := drawing(btc, 0)
		if err := apply(t, repo, owner, create(d)); err != nil {
			t.Fatal(err)
		}
		for _, c := range []workspace.Change{{Drawing: d, Version: 1}, {Drawing: d, Delete: true, Version: 1}, create(d)} {
			if err := apply(t, repo, stranger, c); !errors.Is(err, workspace.ErrVersionMismatch) {
				t.Errorf("stranger %+v: err = %v, want ErrVersionMismatch", c, err)
			}
		}
		check(t, repo, owner, btc, d)
	})

	t.Run("does not change or delete a drawing through another instrument", func(t *testing.T) {
		repo := newRepo(t)
		d := drawing(btc, 0)
		if err := apply(t, repo, owner, create(d)); err != nil {
			t.Fatal(err)
		}
		moved := d
		moved.Instrument = eth
		for _, c := range []workspace.Change{{Drawing: moved, Version: 1}, {Drawing: moved, Delete: true, Version: 1}} {
			if err := apply(t, repo, owner, c); !errors.Is(err, workspace.ErrVersionMismatch) {
				t.Errorf("%+v: err = %v, want ErrVersionMismatch", c, err)
			}
		}
		check(t, repo, owner, btc, d)
	})

	t.Run("does not change drawings on another owner's layout", func(t *testing.T) {
		repo := newRepo(t)
		if err := repo.ApplyDrawings(t.Context(), stranger, layouts[owner], []workspace.Change{create(drawing(btc, 0))}); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		check(t, repo, owner, btc)
	})

	t.Run("keeps each layout's drawings apart", func(t *testing.T) {
		repo := newRepo(t)
		other := id.New(time.UnixMilli(T0 + 4))
		if err := repo.CreateLayout(t.Context(), owner, layoutNamed(other, "Other"), nil); err != nil {
			t.Fatal(err)
		}
		mine, theirs := drawing(btc, 0), drawing(btc, 0)
		if err := apply(t, repo, owner, create(mine)); err != nil {
			t.Fatal(err)
		}
		if err := repo.ApplyDrawings(t.Context(), owner, other, []workspace.Change{create(theirs)}); err != nil {
			t.Fatal(err)
		}
		check(t, repo, owner, btc, mine)
		got, err := repo.Drawings(t.Context(), owner, other, btc)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]workspace.Drawing{theirs}, got); diff != "" {
			t.Errorf("other layout's drawings differ (-want +got):\n%s", diff)
		}
	})
}
