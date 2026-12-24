// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

const usesPage = 100

// SourceUses returns the names of an owner's watchlists and layouts holding
// an instrument of the source with a slug.
func (s *Service) SourceUses(ctx context.Context, owner id.ID, slug string) (watchlists, layouts []string, err error) {
	of := func(key string) bool { return strings.HasPrefix(key, slug+":") }
	for after := ""; ; {
		ws, err := s.watchlists.Watchlists(ctx, owner, after, usesPage)
		if err != nil {
			return nil, nil, fmt.Errorf("source uses: %w", err)
		}
		for _, w := range ws {
			full, err := s.watchlists.Watchlist(ctx, owner, w.ID)
			if err != nil {
				return nil, nil, fmt.Errorf("source uses: %w", err)
			}
			if slices.ContainsFunc(full.Sections, func(sec Section) bool { return slices.ContainsFunc(sec.Items, of) }) {
				watchlists = append(watchlists, w.Name)
			}
		}
		if len(ws) < usesPage {
			break
		}
		after = NameKey(ws[len(ws)-1].Name)
	}
	for after := ""; ; {
		ls, err := s.layouts.Layouts(ctx, owner, after, usesPage)
		if err != nil {
			return nil, nil, fmt.Errorf("source uses: %w", err)
		}
		for _, l := range ls {
			var doc struct{ Panes []struct{ Instrument string } }
			if err := json.Unmarshal(l.Doc, &doc); err != nil {
				return nil, nil, fmt.Errorf("source uses: layout %s: %w", l.ID, err)
			}
			if slices.ContainsFunc(doc.Panes, func(p struct{ Instrument string }) bool { return of(p.Instrument) }) {
				layouts = append(layouts, l.Name)
			}
		}
		if len(ls) < usesPage {
			break
		}
		after = NameKey(ls[len(ls)-1].Name)
	}
	return watchlists, layouts, nil
}
