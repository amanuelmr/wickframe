// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// ArchiveVersion is the version of the export archive's format (FR-USER-08):
// 2 holds alerts, which 1 left empty. An archive of a newer version is
// refused.
const ArchiveVersion int32 = 2

// archivePage is how many layouts or watchlists Export reads at once.
const archivePage = 100

// Archive is everything of an owner's that the workspace holds, without IDs,
// versions or times, so it can be imported into any account.
type Archive struct {
	Layouts    []ArchivedLayout
	Watchlists []Watchlist // Name and Sections
}

// ArchivedLayout is a layout's Name, Doc and Default, with its drawings on
// every instrument.
type ArchivedLayout struct {
	Layout
	Drawings []Drawing
}

// Export returns an owner's layouts with their drawings, and their
// watchlists.
func (s *Service) Export(ctx context.Context, owner id.ID) (Archive, error) {
	var a Archive
	for after := ""; ; {
		ls, err := s.layouts.Layouts(ctx, owner, after, archivePage)
		if err != nil {
			return Archive{}, fmt.Errorf("export layouts: %w", err)
		}
		for _, summary := range ls {
			l, err := s.Layout(ctx, owner, summary.ID)
			if err != nil {
				return Archive{}, fmt.Errorf("export: %w", err)
			}
			ds, err := s.repo.Drawings(ctx, owner, l.ID, "")
			if err != nil {
				return Archive{}, fmt.Errorf("export drawings: %w", err)
			}
			a.Layouts = append(a.Layouts, ArchivedLayout{Layout: l, Drawings: ds})
		}
		if len(ls) < archivePage {
			break
		}
		after = NameKey(ls[len(ls)-1].Name)
	}
	for after := ""; ; {
		ws, err := s.watchlists.Watchlists(ctx, owner, after, archivePage)
		if err != nil {
			return Archive{}, fmt.Errorf("export watchlists: %w", err)
		}
		for _, summary := range ws {
			w, err := s.Watchlist(ctx, owner, summary.ID)
			if err != nil {
				return Archive{}, fmt.Errorf("export: %w", err)
			}
			a.Watchlists = append(a.Watchlists, w)
		}
		if len(ws) < archivePage {
			break
		}
		after = NameKey(ws[len(ws)-1].Name)
	}
	return a, nil
}

// Import adds an archive's layouts, with their drawings, and watchlists to
// an owner's, with new IDs. A name the owner already uses gets " (2)", " (3)"
// and so on; the owner's default layout stays. Everything is validated before
// anything is stored. It returns how many layouts and watchlists it added.
func (s *Service) Import(ctx context.Context, owner id.ID, a Archive) (layouts, watchlists int, err error) {
	for i, l := range a.Layouts {
		at := fmt.Sprintf("body.layouts[%d]", i)
		if a.Layouts[i].Name, err = validName(l.Name); err != nil {
			return 0, 0, relocate(err, at)
		}
		for j, d := range l.Drawings {
			if source, symbol, ok := strings.Cut(d.Instrument, ":"); !ok || source == "" || symbol == "" {
				return 0, 0, &ValidationError{Field: fmt.Sprintf("%s.drawings[%d].instrument", at, j), Message: "must be an instrument key like binance:BTCUSDT"}
			}
			if err := validate(d, fmt.Sprintf("%s.drawings[%d]", at, j)); err != nil {
				return 0, 0, err
			}
		}
	}
	for i, w := range a.Watchlists {
		at := fmt.Sprintf("body.watchlists[%d]", i)
		if a.Watchlists[i].Name, err = validName(w.Name); err != nil {
			return 0, 0, relocate(err, at)
		}
		if a.Watchlists[i].Sections, err = validSections(w.Sections); err != nil {
			return 0, 0, relocate(err, at)
		}
	}
	existing, err := s.Export(ctx, owner)
	if err != nil {
		return 0, 0, err
	}
	layoutNames, watchlistNames := map[string]bool{}, map[string]bool{}
	for _, l := range existing.Layouts {
		layoutNames[NameKey(l.Name)] = true
	}
	for _, w := range existing.Watchlists {
		watchlistNames[NameKey(w.Name)] = true
	}
	for _, al := range a.Layouts {
		l := Layout{ID: id.New(s.clock.Now()), Name: freeName(al.Name, layoutNames), Doc: al.Doc}
		if _, err := s.CreateLayout(ctx, owner, l, nil); err != nil {
			return layouts, watchlists, fmt.Errorf("import layout %q: %w", al.Name, err)
		}
		if err := s.importDrawings(ctx, owner, l.ID, al.Drawings); err != nil {
			return layouts, watchlists, fmt.Errorf("import layout %q: %w", al.Name, err)
		}
		layouts++
	}
	for _, aw := range a.Watchlists {
		w := Watchlist{ID: id.New(s.clock.Now()), Name: freeName(aw.Name, watchlistNames), Sections: aw.Sections}
		if _, err := s.CreateWatchlist(ctx, owner, w); err != nil {
			return layouts, watchlists, fmt.Errorf("import watchlist %q: %w", aw.Name, err)
		}
		watchlists++
	}
	return layouts, watchlists, nil
}

// importDrawings adds drawings, with new IDs, to a layout, an instrument and
// up to MaxChanges at a time.
func (s *Service) importDrawings(ctx context.Context, owner, layout id.ID, ds []Drawing) error {
	byInstrument := map[string][]Change{}
	var order []string
	for _, d := range ds {
		if _, ok := byInstrument[d.Instrument]; !ok {
			order = append(order, d.Instrument)
		}
		d.ID = id.New(s.clock.Now())
		byInstrument[d.Instrument] = append(byInstrument[d.Instrument], Change{Drawing: d})
	}
	for _, instrument := range order {
		cs := byInstrument[instrument]
		for len(cs) > 0 {
			n := min(len(cs), MaxChanges)
			if _, _, err := s.Apply(ctx, owner, layout, instrument, cs[:n]); err != nil {
				return err
			}
			cs = cs[n:]
		}
	}
	return nil
}

// freeName returns name, or name with " (2)", " (3)" and so on, whichever no
// name in taken has, and adds it to taken.
func freeName(name string, taken map[string]bool) string {
	candidate := name
	for n := 2; taken[NameKey(candidate)]; n++ {
		suffix := " (" + strconv.Itoa(n) + ")"
		base := []rune(name)
		if len(base)+len([]rune(suffix)) > MaxName {
			base = base[:MaxName-len([]rune(suffix))]
		}
		candidate = strings.TrimSpace(string(base)) + suffix
	}
	taken[NameKey(candidate)] = true
	return candidate
}

// relocate moves a ValidationError on body.* under at.
func relocate(err error, at string) error {
	var v *ValidationError
	if errors.As(err, &v) {
		return &ValidationError{Field: at + strings.TrimPrefix(v.Field, "body"), Message: v.Message}
	}
	return err
}
