// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// FirstWatchlistName is the name of the watchlist an owner starts with.
const FirstWatchlistName = "Watchlist"

// MaxWatchlistItems is the most rows, headers included, a watchlist holds.
const MaxWatchlistItems = 500

// Watchlist is an ordered list of instrument keys in sections (03 §3).
type Watchlist struct {
	ID   id.ID
	Name string
	// Sections are in order. The first, named "", holds the rows above the
	// first header and may be empty; the others are named.
	Sections  []Section
	Items     int // how many instruments it holds, when listed
	Owner     id.ID
	Access    Access // the reader's
	Version   int32
	CreatedAt int64 // Unix ms UTC
	UpdatedAt int64
}

// Section is a named group of instrument keys, in order.
type Section struct {
	Name  string
	Items []string
}

// WatchlistRepository stores watchlists.
type WatchlistRepository interface {
	// Watchlists returns up to limit of an owner's watchlists after the name
	// key after, by name key, without their sections.
	Watchlists(ctx context.Context, owner id.ID, after string, limit int) ([]Watchlist, error)
	// Watchlist returns one with its sections, or ErrNotFound.
	Watchlist(ctx context.Context, owner, watchlist id.ID) (Watchlist, error)
	// CreateWatchlist stores a new watchlist. It returns ErrNameTaken, or
	// ErrVersionMismatch if the ID is used.
	CreateWatchlist(ctx context.Context, owner id.ID, w Watchlist) error
	// UpdateWatchlist stores w, sections included, if expected is its stored
	// version. It returns ErrNotFound, ErrVersionMismatch or ErrNameTaken.
	UpdateWatchlist(ctx context.Context, owner id.ID, w Watchlist, expected int32) error
	// DeleteWatchlist deletes a watchlist and its items, or returns ErrNotFound.
	DeleteWatchlist(ctx context.Context, owner, watchlist id.ID) error
}

// Watchlists returns a page of an owner's watchlists, first creating the one an
// owner starts with, holding firstItems, if they have none.
func (s *Service) Watchlists(ctx context.Context, owner id.ID, after string, limit int, firstItems func(context.Context) []string) ([]Watchlist, error) {
	ws, err := s.watchlists.Watchlists(ctx, owner, after, limit)
	if err != nil || after != "" || len(ws) > 0 {
		return ws, err //nolint:wrapcheck // the store names the operation
	}
	first := Watchlist{ID: id.New(s.clock.Now()), Name: FirstWatchlistName, Sections: []Section{{Items: firstItems(ctx)}}}
	// Another request may have just made it.
	if _, err := s.CreateWatchlist(ctx, owner, first); err != nil && !errors.Is(err, ErrNameTaken) {
		return nil, err
	}
	return s.watchlists.Watchlists(ctx, owner, after, limit) //nolint:wrapcheck // the store names the operation
}

// Watchlist returns a watchlist a user owns or that is shared with them.
func (s *Service) Watchlist(ctx context.Context, user, watchlist id.ID) (Watchlist, error) {
	owner, a, err := s.access(ctx, KindWatchlist, watchlist, user, AccessRead)
	if err != nil {
		return Watchlist{}, err
	}
	w, err := s.watchlists.Watchlist(ctx, owner, watchlist)
	if err != nil {
		return Watchlist{}, fmt.Errorf("watchlist: %w", err)
	}
	w.Owner, w.Access = owner, a
	return w, nil
}

// CreateWatchlist stores a new watchlist.
func (s *Service) CreateWatchlist(ctx context.Context, owner id.ID, w Watchlist) (Watchlist, error) {
	name, err := validName(w.Name)
	if err != nil {
		return Watchlist{}, err
	}
	if w.Sections, err = validSections(w.Sections); err != nil {
		return Watchlist{}, err
	}
	now := s.clock.Now().UnixMilli()
	w.Name, w.Version, w.CreatedAt, w.UpdatedAt = name, 1, now, now
	if err := s.watchlists.CreateWatchlist(ctx, owner, w); err != nil {
		return Watchlist{}, fmt.Errorf("create watchlist: %w", err)
	}
	return s.Watchlist(ctx, owner, w.ID)
}

// UpdateWatchlist renames a watchlist when name is set and replaces its
// sections when sections is, if expected is its stored version.
func (s *Service) UpdateWatchlist(ctx context.Context, user, watchlist id.ID, expected int32, name *string, sections []Section) (Watchlist, error) {
	w, err := s.Watchlist(ctx, user, watchlist)
	if err != nil {
		return Watchlist{}, err
	}
	if rank(w.Access) < rank(AccessEdit) {
		return Watchlist{}, ErrForbidden
	}
	if w.Version != expected {
		return Watchlist{}, ErrVersionMismatch
	}
	if name != nil {
		if w.Name, err = validName(*name); err != nil {
			return Watchlist{}, err
		}
	}
	if sections != nil {
		if w.Sections, err = validSections(sections); err != nil {
			return Watchlist{}, err
		}
	}
	w.Version, w.UpdatedAt = expected+1, s.clock.Now().UnixMilli()
	if err := s.watchlists.UpdateWatchlist(ctx, w.Owner, w, expected); err != nil {
		return Watchlist{}, fmt.Errorf("update watchlist: %w", err)
	}
	return s.Watchlist(ctx, user, watchlist)
}

// DeleteWatchlist deletes a watchlist of its owner, user, with its shares.
func (s *Service) DeleteWatchlist(ctx context.Context, user, watchlist id.ID) error {
	if _, _, err := s.access(ctx, KindWatchlist, watchlist, user, AccessOwner); err != nil {
		return err
	}
	if err := s.watchlists.DeleteWatchlist(ctx, user, watchlist); err != nil {
		return fmt.Errorf("delete watchlist: %w", err)
	}
	return nil
}

// validSections trims section names and checks that only the first is unnamed,
// that names are unique whatever their case, that no section lists an
// instrument twice and that the rows fit.
func validSections(sections []Section) ([]Section, error) {
	if len(sections) == 0 || sections[0].Name != "" {
		sections = append([]Section{{}}, sections...)
	}
	out := make([]Section, len(sections))
	names := map[string]bool{}
	rows := 0
	for i, sec := range sections {
		field := fmt.Sprintf("body.sections[%d]", i)
		if i > 0 {
			name, err := validName(sec.Name)
			var v *ValidationError
			if errors.As(err, &v) {
				v.Field = field + ".name"
				return nil, v
			}
			if names[NameKey(name)] {
				return nil, &ValidationError{Field: field + ".name", Message: "is already the name of a section"}
			}
			names[NameKey(name)] = true
			sec.Name = name
			rows++
		}
		seen := map[string]bool{}
		for j, key := range sec.Items {
			if source, symbol, ok := strings.Cut(key, ":"); !ok || source == "" || symbol == "" {
				return nil, &ValidationError{Field: fmt.Sprintf("%s.items[%d]", field, j), Message: "must be an instrument key, such as binance:BTCUSDT"}
			}
			if seen[key] {
				return nil, &ValidationError{Field: fmt.Sprintf("%s.items[%d]", field, j), Message: "is already in this section"}
			}
			seen[key] = true
		}
		rows += len(sec.Items)
		out[i] = Section{Name: sec.Name, Items: append([]string{}, sec.Items...)}
	}
	if rows > MaxWatchlistItems {
		return nil, &ValidationError{Field: "body.sections", Message: fmt.Sprintf("must hold at most %d rows and headers", MaxWatchlistItems)}
	}
	return out, nil
}

// Rows flattens sections into stored rows: a header row, with an empty key,
// before each named section's instruments.
func Rows(sections []Section) (section, key []string) {
	for i, sec := range sections {
		if i > 0 {
			section, key = append(section, sec.Name), append(key, "")
		}
		for _, k := range sec.Items {
			section, key = append(section, sec.Name), append(key, k)
		}
	}
	return section, key
}

// FromRows is the inverse of Rows.
func FromRows(section, key []string) []Section {
	out := []Section{{Items: []string{}}}
	for i, k := range key {
		if k == "" {
			out = append(out, Section{Name: section[i], Items: []string{}})
			continue
		}
		last := &out[len(out)-1]
		last.Items = append(last.Items, k)
	}
	return out
}
