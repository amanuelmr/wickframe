// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Errors a layout change can fail with.
var (
	ErrNotFound   = errors.New("not found")
	ErrNameTaken  = errors.New("name already used")
	ErrLastLayout = errors.New("last layout")
)

// DocVersion is the schema version layout documents are written with.
const DocVersion int32 = 1

// MaxName is the longest layout name, in characters.
const MaxName = 80

// FirstName is the name of the layout an owner starts with.
const FirstName = "Untitled"

// Layout is a named chart workspace (03 §3). Doc is the layout document, at
// SchemaVersion as stored and at DocVersion once read through the Service.
type Layout struct {
	ID            id.ID
	Name          string
	Doc           json.RawMessage
	SchemaVersion int32
	Default       bool
	Drawings      int // how many drawings it has, when read
	Owner         id.ID
	Access        Access // the reader's
	Version       int32
	CreatedAt     int64 // Unix ms UTC
	UpdatedAt     int64
}

// LayoutPatch changes the fields that are set.
type LayoutPatch struct {
	Name    *string
	Doc     json.RawMessage
	Default *bool
}

// LayoutRepository stores layouts.
type LayoutRepository interface {
	// Layouts returns up to limit of an owner's layouts after the name key
	// after, by name key.
	Layouts(ctx context.Context, owner id.ID, after string, limit int) ([]Layout, error)
	// Layout returns one, or ErrNotFound.
	Layout(ctx context.Context, owner, layout id.ID) (Layout, error)
	// CreateLayout stores a new layout, making it the only default if it is
	// one, and copies the drawings of copyFrom when it is set. It returns
	// ErrNameTaken, ErrVersionMismatch if the ID is used, or ErrNotFound if
	// copyFrom is not the owner's.
	CreateLayout(ctx context.Context, owner id.ID, l Layout, copyFrom *id.ID) error
	// UpdateLayout stores l if expected is its stored version, making it the
	// only default if it is one. It returns ErrNotFound, ErrVersionMismatch or
	// ErrNameTaken.
	UpdateLayout(ctx context.Context, owner id.ID, l Layout, expected int32) error
	// DeleteLayout deletes a layout and its drawings. The most recently updated
	// other layout becomes the default if it was. It returns ErrNotFound, or
	// ErrLastLayout for the owner's only layout.
	DeleteLayout(ctx context.Context, owner, layout id.ID) error
}

// NameKey is the form of a name that must be unique per owner, so names that
// differ only in case clash.
func NameKey(name string) string { return strings.ToLower(name) }

// FirstDoc is the document of a layout that opens instrument in 1m candles
// with volume, as the chart does with no settings.
func FirstDoc(instrument string) json.RawMessage {
	doc, _ := json.Marshal(map[string]any{"panes": []map[string]any{{
		"instrument": instrument, "tf": "1m", "type": "candles", "volume": true, "indicators": []any{},
	}}})
	return doc
}

// Layouts returns a page of an owner's layouts, first creating the one an owner
// starts with from firstInstrument if they have none.
func (s *Service) Layouts(ctx context.Context, owner id.ID, after string, limit int, firstInstrument func(context.Context) string) ([]Layout, error) {
	ls, err := s.ownLayouts(ctx, owner, after, limit)
	if err != nil || after != "" || len(ls) > 0 {
		return ls, err
	}
	first := Layout{ID: id.New(s.clock.Now()), Name: FirstName, Doc: FirstDoc(firstInstrument(ctx)), Default: true}
	// Another request may have just made it.
	if _, err := s.CreateLayout(ctx, owner, first, nil); err != nil && !errors.Is(err, ErrNameTaken) {
		return nil, err
	}
	return s.ownLayouts(ctx, owner, after, limit)
}

func (s *Service) ownLayouts(ctx context.Context, owner id.ID, after string, limit int) ([]Layout, error) {
	ls, err := upgrade(s.layouts.Layouts(ctx, owner, after, limit))
	for i := range ls {
		ls[i].Owner, ls[i].Access = owner, AccessOwner
	}
	return ls, err
}

// Layout returns a layout a user owns or that is shared with them. Only its
// owner sees whether it is their default.
func (s *Service) Layout(ctx context.Context, user, layout id.ID) (Layout, error) {
	owner, a, err := s.access(ctx, KindLayout, layout, user, AccessRead)
	if err != nil {
		return Layout{}, err
	}
	l, err := s.layouts.Layout(ctx, owner, layout)
	if err != nil {
		return Layout{}, fmt.Errorf("layout: %w", err)
	}
	ls, err := upgrade([]Layout{l}, nil)
	if err != nil {
		return Layout{}, err
	}
	l = ls[0]
	l.Owner, l.Access = owner, a
	l.Default = l.Default && a == AccessOwner
	return l, nil
}

// CreateLayout stores a new layout, with copies of copyFrom's drawings if set.
func (s *Service) CreateLayout(ctx context.Context, owner id.ID, l Layout, copyFrom *id.ID) (Layout, error) {
	name, err := validName(l.Name)
	if err != nil {
		return Layout{}, err
	}
	now := s.clock.Now().UnixMilli()
	l.Name, l.SchemaVersion, l.Version, l.CreatedAt, l.UpdatedAt = name, DocVersion, 1, now, now
	if err := s.layouts.CreateLayout(ctx, owner, l, copyFrom); err != nil {
		return Layout{}, fmt.Errorf("create layout: %w", err)
	}
	return s.Layout(ctx, owner, l.ID)
}

// UpdateLayout applies p to a layout if expected is its stored version. An
// editor may change its name and document; only its owner, its default.
func (s *Service) UpdateLayout(ctx context.Context, user, layout id.ID, expected int32, p LayoutPatch) (Layout, error) {
	l, err := s.Layout(ctx, user, layout)
	if err != nil {
		return Layout{}, err
	}
	if rank(l.Access) < rank(AccessEdit) || p.Default != nil && l.Access != AccessOwner {
		return Layout{}, ErrForbidden
	}
	if l.Version != expected {
		return Layout{}, ErrVersionMismatch
	}
	if p.Name != nil {
		if l.Name, err = validName(*p.Name); err != nil {
			return Layout{}, err
		}
	}
	if p.Doc != nil {
		l.Doc = p.Doc
	}
	if p.Default != nil {
		l.Default = *p.Default
	}
	l.Version, l.UpdatedAt = expected+1, s.clock.Now().UnixMilli()
	if err := s.layouts.UpdateLayout(ctx, l.Owner, l, expected); err != nil {
		return Layout{}, fmt.Errorf("update layout: %w", err)
	}
	s.publish(Event{Kind: KindLayout, Resource: layout, What: "layout"})
	return s.Layout(ctx, user, layout)
}

// DeleteLayout deletes a layout of its owner, user, with its drawings and
// shares.
func (s *Service) DeleteLayout(ctx context.Context, user, layout id.ID) error {
	if _, _, err := s.access(ctx, KindLayout, layout, user, AccessOwner); err != nil {
		return err
	}
	if err := s.layouts.DeleteLayout(ctx, user, layout); err != nil {
		return fmt.Errorf("delete layout: %w", err)
	}
	s.publish(Event{Kind: KindLayout, Resource: layout, What: "deleted"})
	return nil
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n == 0 || n > MaxName {
		return "", &ValidationError{Field: "body.name", Message: fmt.Sprintf("must be 1 to %d characters", MaxName)}
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", &ValidationError{Field: "body.name", Message: "must not hold control characters"}
	}
	return name, nil
}

// upgrade migrates documents stored at an older schema version forward; there
// is only version 1 so far.
func upgrade(ls []Layout, err error) ([]Layout, error) {
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		if l.SchemaVersion != DocVersion {
			return nil, fmt.Errorf("layout %s: unknown schema version %d", l.ID, l.SchemaVersion)
		}
	}
	return ls, nil
}
