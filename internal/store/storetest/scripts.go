// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

func newScript(owner id.ID, title string, at int64) script.Script {
	return script.Script{
		ID: id.New(time.UnixMilli(at)), Owner: owner, Source: "indicator(title = \"" + title + "\")",
		Declaration: scriptrt.Declaration{
			Title: title, Pane: indicator.PaneSeparate, Lookback: 50,
			Params: []indicator.Param{
				{ID: "length", Title: "length", Kind: indicator.ParamInt, Default: 14, Min: 1, Max: 500},
				{ID: "k", Title: "k", Kind: indicator.ParamNumber, Default: 2.5, Min: 0, Max: 10},
				{ID: "src", Title: "src", Kind: indicator.ParamSource, Default: indicator.Source("hl2")},
			},
			Plots: []indicator.OutputDesc{{ID: "v", Kind: indicator.OutputLine}},
		},
		Version: 1, CreatedAt: at, UpdatedAt: at,
	}
}

// TestScripts runs the script.Repository contract. newStore must return an
// empty, migrated store each time it is called.
func TestScripts(t *testing.T, newStore func(t *testing.T) script.Repository) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0))

	t.Run("round trips with the declaration's types, lists an owner's oldest first and hides others'", func(t *testing.T) {
		s := newStore(t)
		a, b, theirs := newScript(owner, "a", T0+1), newScript(owner, "b", T0+2), newScript(stranger, "c", T0+3)
		for _, sc := range []script.Script{a, b, theirs} {
			if err := s.CreateScript(t.Context(), sc); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.Script(t.Context(), owner, a.ID); err != nil || !cmp.Equal(got, a) {
			t.Errorf("Script = %+v, %v; diff %s", got, err, cmp.Diff(a, got))
		}
		if _, err := s.Script(t.Context(), owner, theirs.ID); !errors.Is(err, script.ErrNotFound) {
			t.Errorf("another owner's script = %v, want ErrNotFound", err)
		}
		if got, err := s.Scripts(t.Context(), owner); err != nil || len(got) != 2 || got[0].ID != a.ID || got[1].ID != b.ID {
			t.Errorf("Scripts = %+v, %v, want a then b", got, err)
		}
	})

	t.Run("updates at the expected version only, and records a stop for its version only", func(t *testing.T) {
		s := newStore(t)
		sc := newScript(owner, "a", T0+1)
		if err := s.CreateScript(t.Context(), sc); err != nil {
			t.Fatal(err)
		}
		if err := s.DisableScript(t.Context(), sc.ID, 1, "took too many steps"); err != nil {
			t.Fatal(err)
		}
		next := sc
		next.Source, next.Declaration.Title, next.Version, next.UpdatedAt = "indicator(title = \"b\")", "b", 2, T0+5
		if err := s.UpdateScript(t.Context(), next, 1); err != nil {
			t.Fatal(err)
		}
		if err := s.DisableScript(t.Context(), sc.ID, 1, "stale"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Script(t.Context(), owner, sc.ID); !cmp.Equal(got, next) {
			t.Errorf("after update: %s", cmp.Diff(next, got))
		}
		if err := s.UpdateScript(t.Context(), next, 1); !errors.Is(err, script.ErrVersionMismatch) {
			t.Errorf("update at a stale version = %v, want ErrVersionMismatch", err)
		}
		theirs := next
		theirs.Owner = stranger
		if err := s.UpdateScript(t.Context(), theirs, 2); !errors.Is(err, script.ErrNotFound) {
			t.Errorf("update another owner's = %v, want ErrNotFound", err)
		}
		if err := s.DeleteScript(t.Context(), stranger, sc.ID); !errors.Is(err, script.ErrNotFound) {
			t.Errorf("delete another owner's = %v, want ErrNotFound", err)
		}
		if err := s.DeleteScript(t.Context(), owner, sc.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Script(t.Context(), owner, sc.ID); !errors.Is(err, script.ErrNotFound) {
			t.Errorf("a deleted script = %v, want ErrNotFound", err)
		}
	})
}
