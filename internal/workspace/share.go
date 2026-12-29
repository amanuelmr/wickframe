// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// ErrForbidden is returned when a user who may see a layout or watchlist,
// shared with them, asks to do what only its owner, or an editor, may.
var ErrForbidden = errors.New("forbidden")

// Kind is a kind of resource an owner shares (FR-USER-05).
type Kind string

// The kinds of resource that are shared. Alerts are not: they stay private.
const (
	KindLayout    Kind = "layout"
	KindWatchlist Kind = "watchlist"
)

// Access is what a user may do with a layout or watchlist.
type Access string

// The levels of access. Only the owner shares, deletes, or makes a layout
// their default.
const (
	AccessRead  Access = "read"
	AccessEdit  Access = "edit"
	AccessOwner Access = "owner"
)

// Share gives a user access to an owner's layout, with its drawings, or
// watchlist.
type Share struct {
	Kind      Kind
	Resource  id.ID
	User      id.ID
	Username  string // when read
	Access    Access // read or edit
	CreatedAt int64  // Unix ms UTC
}

// Shared is a layout or watchlist shared with a user.
type Shared struct {
	Kind      Kind
	Resource  id.ID
	Name      string
	Owner     id.ID
	OwnerName string
	Access    Access
	UpdatedAt int64 // Unix ms UTC
}

// ShareRepository stores shares.
type ShareRepository interface {
	// Access returns the owner of a resource and user's access to it: owner,
	// that of its share with them, or ErrNotFound if there is neither.
	Access(ctx context.Context, kind Kind, resource, user id.ID) (id.ID, Access, error)
	// PutShare stores a share, replacing the access of one with the same user.
	PutShare(ctx context.Context, s Share) error
	// DeleteShare deletes a share, or returns ErrNotFound.
	DeleteShare(ctx context.Context, kind Kind, resource, user id.ID) error
	// Shares returns a resource's shares, by username.
	Shares(ctx context.Context, kind Kind, resource id.ID) ([]Share, error)
	// SharedWith returns what is shared with a user, by name.
	SharedWith(ctx context.Context, user id.ID) ([]Shared, error)
}

// Event tells that a layout, its drawings, or who may see it changed, for
// those showing it live. A change of access is told on the resource's
// topic, so each subscriber checks its own access again.
type Event struct {
	Kind       Kind
	Resource   id.ID
	What       string // "layout", "drawings", "access" or "deleted"
	Instrument string // of the drawings
}

// Topic is the bus topic of a resource's events.
func Topic(kind Kind, resource id.ID) string { return string(kind) + ":" + resource.String() }

// access returns the owner of a resource and user's access to it, as
// ErrNotFound when they have none and ErrForbidden when it is less than need.
func (s *Service) access(ctx context.Context, kind Kind, resource, user id.ID, need Access) (id.ID, Access, error) {
	owner, a, err := s.shares.Access(ctx, kind, resource, user)
	if err != nil {
		return id.ID{}, "", fmt.Errorf("%s %s: %w", kind, resource, err)
	}
	if rank(a) < rank(need) {
		return owner, a, ErrForbidden
	}
	return owner, a, nil
}

func rank(a Access) int {
	switch a {
	case AccessRead:
		return 1
	case AccessEdit:
		return 2
	case AccessOwner:
		return 3
	}
	return 0
}

// AccessOf returns user's access to a resource, or ErrNotFound.
func (s *Service) AccessOf(ctx context.Context, kind Kind, resource, user id.ID) (Access, error) {
	_, a, err := s.access(ctx, kind, resource, user, AccessRead)
	return a, err
}

// Shares returns the shares of a resource of its owner, user.
func (s *Service) Shares(ctx context.Context, kind Kind, resource, user id.ID) ([]Share, error) {
	if _, _, err := s.access(ctx, kind, resource, user, AccessOwner); err != nil {
		return nil, err
	}
	sh, err := s.shares.Shares(ctx, kind, resource)
	if err != nil {
		return nil, fmt.Errorf("shares of %s %s: %w", kind, resource, err)
	}
	return sh, nil
}

// Share gives grantee access to a resource of its owner, user, or changes the
// access of an existing share.
func (s *Service) Share(ctx context.Context, kind Kind, resource, user, grantee id.ID, a Access) (Share, error) {
	if a != AccessRead && a != AccessEdit {
		return Share{}, &ValidationError{Field: "body.access", Message: "must be read or edit"}
	}
	if grantee == user {
		return Share{}, &ValidationError{Field: "body.username", Message: "is the owner"}
	}
	if _, _, err := s.access(ctx, kind, resource, user, AccessOwner); err != nil {
		return Share{}, err
	}
	sh := Share{Kind: kind, Resource: resource, User: grantee, Access: a, CreatedAt: s.clock.Now().UnixMilli()}
	if err := s.shares.PutShare(ctx, sh); err != nil {
		return Share{}, fmt.Errorf("share %s %s: %w", kind, resource, err)
	}
	s.publish(Event{Kind: kind, Resource: resource, What: "access"})
	return sh, nil
}

// Unshare ends grantee's access to a resource of its owner, user, at once.
func (s *Service) Unshare(ctx context.Context, kind Kind, resource, user, grantee id.ID) error {
	if _, _, err := s.access(ctx, kind, resource, user, AccessOwner); err != nil {
		return err
	}
	if err := s.shares.DeleteShare(ctx, kind, resource, grantee); err != nil {
		return fmt.Errorf("unshare %s %s: %w", kind, resource, err)
	}
	s.publish(Event{Kind: kind, Resource: resource, What: "access"})
	return nil
}

// SharedWith returns the layouts and watchlists shared with a user.
func (s *Service) SharedWith(ctx context.Context, user id.ID) ([]Shared, error) {
	sh, err := s.shares.SharedWith(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("shared with %s: %w", user, err)
	}
	return sh, nil
}

func (s *Service) publish(e Event) {
	if s.events != nil {
		s.events(e)
	}
}
