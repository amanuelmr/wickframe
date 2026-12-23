// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

func layoutNamed(l id.ID, name string) workspace.Layout {
	return workspace.Layout{
		ID: l, Name: name, Doc: workspace.FirstDoc("fake:DEMO"), SchemaVersion: workspace.DocVersion,
		Version: 1, CreatedAt: T0, UpdatedAt: T0,
	}
}

// compact is b with its keys sorted and no spaces, as jsonb may store it otherwise.
func compact(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestLayouts runs the LayoutRepository contract. newRepo must return an empty,
// migrated store each time it is called.
func TestLayouts(t *testing.T, newRepo func(t *testing.T) workspace.Repository) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0+1))
	n := int64(10)
	next := func(name string) workspace.Layout {
		n++
		return layoutNamed(id.New(time.UnixMilli(T0+n)), name)
	}
	create := func(t *testing.T, repo workspace.Repository, who id.ID, ls ...workspace.Layout) {
		t.Helper()
		for _, l := range ls {
			if err := repo.CreateLayout(t.Context(), who, l, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	list := func(t *testing.T, repo workspace.Repository, who id.ID) []workspace.Layout {
		t.Helper()
		ls, err := repo.Layouts(t.Context(), who, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		return ls
	}
	names := func(ls []workspace.Layout) (out []string) {
		for _, l := range ls {
			out = append(out, l.Name)
		}
		return out
	}
	defaults := func(ls []workspace.Layout) (out []string) {
		for _, l := range ls {
			if l.Default {
				out = append(out, l.Name)
			}
		}
		return out
	}
	trend := func(instrument string) workspace.Change {
		n++
		return workspace.Change{Drawing: workspace.Drawing{
			ID: id.New(time.UnixMilli(T0 + n)), Instrument: instrument, Tool: workspace.TrendLine,
			Anchors: []workspace.Anchor{{T: T0, P: 1}, {T: T0 + 60_000, P: 2}},
			Style:   workspace.Style{Color: "ink", Width: 1}, V: 1, Version: 1, UpdatedAt: T0,
		}}
	}

	t.Run("round trips every field and pages by name, per owner", func(t *testing.T) {
		repo := newRepo(t)
		swing := next("Swing BTC")
		swing.Doc = []byte(`{"panes":[{"instrument":"binance:BTCUSDT","tf":"4h","type":"line","volume":false,"indicators":[{"id":"sma","params":{"length":20}}],"range":{"from":1,"to":2}}]}`)
		swing.Default = true
		create(t, repo, owner, next("beta"), swing, next("Alpha"))
		create(t, repo, stranger, next("Mine"))
		if err := repo.ApplyDrawings(t.Context(), owner, swing.ID, []workspace.Change{trend("binance:BTCUSDT"), trend("binance:ETHUSDT")}); err != nil {
			t.Fatal(err)
		}
		got, err := repo.Layout(t.Context(), owner, swing.ID)
		if err != nil {
			t.Fatal(err)
		}
		swing.Drawings = 2
		if diff := cmp.Diff(swing, got, cmp.Transformer("json", func(b json.RawMessage) string { return compact(t, b) })); diff != "" {
			t.Errorf("layout differs (-want +got):\n%s", diff)
		}
		first, err := repo.Layouts(t.Context(), owner, "", 2)
		if err != nil {
			t.Fatal(err)
		}
		rest, err := repo.Layouts(t.Context(), owner, workspace.NameKey(first[1].Name), 2)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := append(names(first), names(rest)...), []string{"Alpha", "beta", "Swing BTC"}; !cmp.Equal(got, want) {
			t.Errorf("pages = %v, want %v", got, want)
		}
		if _, err := repo.Layout(t.Context(), stranger, swing.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("stranger's read: err = %v, want ErrNotFound", err)
		}
	})

	t.Run("keeps names unique per owner whatever their case", func(t *testing.T) {
		repo := newRepo(t)
		a, b := next("Swing"), next("Day")
		create(t, repo, owner, a, b)
		create(t, repo, stranger, next("Swing"))
		if err := repo.CreateLayout(t.Context(), owner, next("SWING"), nil); !errors.Is(err, workspace.ErrNameTaken) {
			t.Errorf("create: err = %v, want ErrNameTaken", err)
		}
		b.Name, b.Version = "swing", 2
		if err := repo.UpdateLayout(t.Context(), owner, b, 1); !errors.Is(err, workspace.ErrNameTaken) {
			t.Errorf("rename: err = %v, want ErrNameTaken", err)
		}
		a.Name, a.Version = "SWING", 2
		if err := repo.UpdateLayout(t.Context(), owner, a, 1); err != nil {
			t.Errorf("recase own name: %v", err)
		}
	})

	t.Run("updates only the version stored, and refuses an ID used", func(t *testing.T) {
		repo := newRepo(t)
		l := next("Swing")
		create(t, repo, owner, l)
		l.Name, l.Version = "Day", 2
		if err := repo.UpdateLayout(t.Context(), owner, l, 1); err != nil {
			t.Fatal(err)
		}
		for name, expected := range map[string]int32{"stale": 1, "ahead": 5} {
			if err := repo.UpdateLayout(t.Context(), owner, l, expected); !errors.Is(err, workspace.ErrVersionMismatch) {
				t.Errorf("%s: err = %v, want ErrVersionMismatch", name, err)
			}
		}
		if err := repo.UpdateLayout(t.Context(), stranger, l, 2); !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Errorf("stranger: err = %v, want ErrVersionMismatch", err)
		}
		again := l
		again.Name = "Other"
		if err := repo.CreateLayout(t.Context(), owner, again, nil); !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Errorf("same ID: err = %v, want ErrVersionMismatch", err)
		}
		if got := names(list(t, repo, owner)); !cmp.Equal(got, []string{"Day"}) {
			t.Errorf("layouts = %v, want [Day]", got)
		}
	})

	t.Run("has one default per owner", func(t *testing.T) {
		repo := newRepo(t)
		a, b := next("A"), next("B")
		a.Default, b.Default = true, true
		create(t, repo, owner, a, b)
		theirs := next("T")
		theirs.Default = true
		create(t, repo, stranger, theirs)
		if got := defaults(list(t, repo, owner)); !cmp.Equal(got, []string{"B"}) {
			t.Errorf("after create: defaults = %v, want [B]", got)
		}
		a.Version = 2
		if err := repo.UpdateLayout(t.Context(), owner, a, 1); err != nil {
			t.Fatal(err)
		}
		if got := defaults(list(t, repo, owner)); !cmp.Equal(got, []string{"A"}) {
			t.Errorf("after update: defaults = %v, want [A]", got)
		}
		if got := defaults(list(t, repo, stranger)); !cmp.Equal(got, []string{"T"}) {
			t.Errorf("stranger's defaults = %v, want [T]", got)
		}
	})

	t.Run("deletes a layout with its drawings, and passes the default on to the newest", func(t *testing.T) {
		repo := newRepo(t)
		old, newest, gone := next("Old"), next("Newest"), next("Gone")
		newest.UpdatedAt = T0 + 1
		gone.Default = true
		create(t, repo, owner, old, newest, gone)
		create(t, repo, stranger, next("Theirs"))
		if err := repo.ApplyDrawings(t.Context(), owner, gone.ID, []workspace.Change{trend("binance:BTCUSDT")}); err != nil {
			t.Fatal(err)
		}
		if err := repo.DeleteLayout(t.Context(), stranger, gone.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("stranger: err = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteLayout(t.Context(), owner, gone.ID); err != nil {
			t.Fatal(err)
		}
		ls := list(t, repo, owner)
		if got := names(ls); !cmp.Equal(got, []string{"Newest", "Old"}) {
			t.Errorf("layouts = %v, want [Newest Old]", got)
		}
		if got := defaults(ls); !cmp.Equal(got, []string{"Newest"}) {
			t.Errorf("defaults = %v, want [Newest]", got)
		}
		if ds, err := repo.Drawings(t.Context(), owner, gone.ID, "binance:BTCUSDT"); err != nil || len(ds) > 0 {
			t.Errorf("drawings of the deleted layout = %v, %v; want none", ds, err)
		}
		if err := repo.DeleteLayout(t.Context(), owner, old.ID); err != nil {
			t.Fatal(err)
		}
		if err := repo.DeleteLayout(t.Context(), owner, newest.ID); !errors.Is(err, workspace.ErrLastLayout) {
			t.Errorf("last: err = %v, want ErrLastLayout", err)
		}
	})

	t.Run("copies another layout's drawings into a new one", func(t *testing.T) {
		repo := newRepo(t)
		from, theirs := next("From"), next("Theirs")
		create(t, repo, owner, from)
		create(t, repo, stranger, theirs)
		d := trend("binance:BTCUSDT")
		if err := repo.ApplyDrawings(t.Context(), owner, from.ID, []workspace.Change{d}); err != nil {
			t.Fatal(err)
		}
		to := next("To")
		if err := repo.CreateLayout(t.Context(), owner, to, &from.ID); err != nil {
			t.Fatal(err)
		}
		got, err := repo.Drawings(t.Context(), owner, to.ID, "binance:BTCUSDT")
		if err != nil || len(got) != 1 {
			t.Fatalf("copied drawings = %v, %v; want one", got, err)
		}
		want := d.Drawing
		want.ID, want.UpdatedAt = got[0].ID, to.CreatedAt
		if got[0].ID == d.Drawing.ID {
			t.Error("the copy kept the drawing's ID")
		}
		if diff := cmp.Diff(want, got[0]); diff != "" {
			t.Errorf("copy differs (-want +got):\n%s", diff)
		}
		if err := repo.CreateLayout(t.Context(), owner, next("Stolen"), &theirs.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("copy from a stranger: err = %v, want ErrNotFound", err)
		}
		if got := names(list(t, repo, owner)); !cmp.Equal(got, []string{"From", "To"}) {
			t.Errorf("layouts = %v, want [From To]", got)
		}
	})
}
