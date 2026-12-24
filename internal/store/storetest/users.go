// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestUsers runs the identity.Repository contract. newRepo must return an
// empty, migrated store each time it is called.
func TestUsers(t *testing.T, newRepo func(t *testing.T) identity.Repository) {
	user := func(name string, role identity.Role) identity.User {
		return identity.User{ID: id.New(time.UnixMilli(T0)), Username: name, Role: role, Status: identity.StatusActive, Epoch: 1, Version: 1, CreatedAt: T0, UpdatedAt: T0}
	}

	t.Run("a new database holds the unclaimed personal owner", func(t *testing.T) {
		repo := newRepo(t)
		u, err := repo.User(t.Context(), identity.PersonalOwner)
		if err != nil || u.Status != identity.StatusSetup || u.Role != identity.RoleAdmin {
			t.Errorf("personal owner = %+v, %v, want an admin in setup", u, err)
		}
		if n, err := repo.Admins(t.Context()); n != 0 || err != nil {
			t.Errorf("Admins = %d, %v, want 0", n, err)
		}
		if us, err := repo.Users(t.Context()); len(us) != 0 || err != nil {
			t.Errorf("Users = %+v, %v, want none", us, err)
		}
		if _, _, err := repo.UserByName(t.Context(), ""); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("UserByName of the unclaimed owner = %v, want ErrNotFound", err)
		}
		if _, err := repo.User(t.Context(), id.New(time.UnixMilli(T0))); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("User(unknown) = %v, want ErrNotFound", err)
		}
	})

	t.Run("claiming the owner makes it an active user once", func(t *testing.T) {
		repo := newRepo(t)
		root := user("Root", identity.RoleAdmin)
		root.ID = identity.PersonalOwner
		if err := repo.ClaimUser(t.Context(), root, "hash-1"); err != nil {
			t.Fatal(err)
		}
		got, pw, err := repo.UserByName(t.Context(), "root")
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(root, got); diff != "" {
			t.Errorf("claimed user differs (-want +got):\n%s", diff)
		}
		if pw != (identity.Password{Hash: "hash-1"}) {
			t.Errorf("password = %+v", pw)
		}
		if n, _ := repo.Admins(t.Context()); n != 1 {
			t.Errorf("Admins = %d, want 1", n)
		}
		if err := repo.ClaimUser(t.Context(), root, "hash-2"); !errors.Is(err, identity.ErrSetupDone) {
			t.Errorf("claiming it again = %v, want ErrSetupDone", err)
		}
	})

	t.Run("usernames are unique by key", func(t *testing.T) {
		repo := newRepo(t)
		ann := user("ann", identity.RoleMember)
		if err := repo.CreateUser(t.Context(), ann, "h"); err != nil {
			t.Fatal(err)
		}
		other := user("ANN", identity.RoleMember)
		if err := repo.CreateUser(t.Context(), other, "h"); !errors.Is(err, identity.ErrNameTaken) {
			t.Errorf("CreateUser(ANN) = %v, want ErrNameTaken", err)
		}
		owner := user("Ann", identity.RoleAdmin)
		owner.ID = identity.PersonalOwner
		if err := repo.ClaimUser(t.Context(), owner, "h"); !errors.Is(err, identity.ErrNameTaken) {
			t.Errorf("ClaimUser(Ann) = %v, want ErrNameTaken", err)
		}
		if err := repo.CreateUser(t.Context(), user("bob", identity.RoleAdmin), "h"); err != nil {
			t.Fatal(err)
		}
		us, err := repo.Users(t.Context())
		if err != nil || len(us) != 2 || us[0].Username != "ann" || us[1].Username != "bob" {
			t.Errorf("Users = %+v, %v, want ann then bob", us, err)
		}
	})

	t.Run("an update needs the stored version", func(t *testing.T) {
		repo := newRepo(t)
		ann := user("ann", identity.RoleMember)
		if err := repo.CreateUser(t.Context(), ann, "h"); err != nil {
			t.Fatal(err)
		}
		up := ann
		up.Role, up.Epoch, up.Version, up.UpdatedAt = identity.RoleAdmin, 2, 2, T0+1
		if err := repo.UpdateUser(t.Context(), up, 1); err != nil {
			t.Fatal(err)
		}
		if got, err := repo.User(t.Context(), ann.ID); err != nil || got != up {
			t.Errorf("User = %+v, %v, want %+v", got, err, up)
		}
		if err := repo.UpdateUser(t.Context(), up, 1); !errors.Is(err, identity.ErrVersionMismatch) {
			t.Errorf("UpdateUser at a stale version = %v, want ErrVersionMismatch", err)
		}
		gone := user("gone", identity.RoleMember)
		if err := repo.UpdateUser(t.Context(), gone, 1); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("UpdateUser of an unknown user = %v, want ErrNotFound", err)
		}
	})

	t.Run("a new password clears the failures", func(t *testing.T) {
		repo := newRepo(t)
		ann := user("ann", identity.RoleMember)
		if err := repo.CreateUser(t.Context(), ann, "h1"); err != nil {
			t.Fatal(err)
		}
		// Concurrent failures are each counted.
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				if _, err := repo.RecordFailure(t.Context(), ann.ID); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n, err := repo.RecordFailure(t.Context(), ann.ID); n != 6 || err != nil {
			t.Fatalf("the sixth failure in a row = %d, %v", n, err)
		}
		// A lock only ever lengthens.
		for _, until := range []int64{T0 + 60_000, T0 + 30_000} {
			if err := repo.Lock(t.Context(), ann.ID, until); err != nil {
				t.Fatal(err)
			}
		}
		if _, pw, _ := repo.UserByName(t.Context(), "ann"); pw != (identity.Password{Hash: "h1", Failures: 6, LockedUntil: T0 + 60_000}) {
			t.Errorf("after the failures and locks, password = %+v", pw)
		}
		if err := repo.SetPassword(t.Context(), ann.ID, "h2", T0+1); err != nil {
			t.Fatal(err)
		}
		if _, pw, _ := repo.UserByName(t.Context(), "ann"); pw != (identity.Password{Hash: "h2"}) {
			t.Errorf("after SetPassword, password = %+v", pw)
		}
	})
}

// TestTokens runs the identity.TokenRepository contract. newRepo must return
// an empty, migrated store each time it is called.
func TestTokens(t *testing.T, newRepo func(t *testing.T) identity.Repository) {
	repo := newRepo(t)
	ctx := t.Context()
	ann := identity.User{ID: id.New(time.UnixMilli(T0)), Username: "ann", Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
	bob := identity.User{ID: id.New(time.UnixMilli(T0)), Username: "bob", Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
	for _, u := range []identity.User{ann, bob} {
		if err := repo.CreateUser(ctx, u, "h"); err != nil {
			t.Fatal(err)
		}
	}
	hash := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	older := identity.Token{ID: id.New(time.UnixMilli(T0)), User: ann.ID, Name: "CI", Scopes: []identity.Scope{identity.ScopeRead, identity.ScopeWrite}, CreatedAt: T0, ExpiresAt: T0 + 1000}
	newer := identity.Token{ID: id.New(time.UnixMilli(T0 + 1)), User: ann.ID, Name: "laptop", Scopes: []identity.Scope{identity.ScopeRead}, CreatedAt: T0 + 1}
	for i, tok := range []identity.Token{older, newer} {
		if err := repo.CreateToken(ctx, tok, hash(byte(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CreateToken(ctx, identity.Token{ID: id.New(time.UnixMilli(T0)), User: bob.ID, Name: "x", Scopes: []identity.Scope{identity.ScopeRead}}, hash(1)); err == nil {
		t.Error("a second token with the same hash was stored")
	}
	got, err := repo.Tokens(ctx, ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]identity.Token{newer, older}, got); diff != "" {
		t.Errorf("ann's tokens differ (-want +got):\n%s", diff)
	}
	tok, h, err := repo.Token(ctx, older.ID)
	if err != nil || !bytes.Equal(h, hash(1)) {
		t.Fatalf("Token = %+v %x %v", tok, h, err)
	}
	if diff := cmp.Diff(older, tok); diff != "" {
		t.Errorf("token differs (-want +got):\n%s", diff)
	}
	if err := repo.UseToken(ctx, older.ID, T0+500); err != nil {
		t.Fatal(err)
	}
	if tok, _, _ := repo.Token(ctx, older.ID); tok.LastUsed != T0+500 {
		t.Errorf("last used = %d, want %d", tok.LastUsed, T0+500)
	}
	if err := repo.RevokeToken(ctx, bob.ID, older.ID, T0+2); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("bob revoking ann's token = %v, want ErrNotFound", err)
	}
	if err := repo.RevokeToken(ctx, ann.ID, older.ID, T0+2); err != nil {
		t.Fatal(err)
	}
	if err := repo.RevokeToken(ctx, ann.ID, older.ID, T0+3); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("revoking it again = %v, want ErrNotFound", err)
	}
	if _, _, err := repo.Token(ctx, older.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("a revoked token = %v, want ErrNotFound", err)
	}
	if got, _ := repo.Tokens(ctx, ann.ID); len(got) != 1 || got[0].ID != newer.ID {
		t.Errorf("tokens after revoking = %+v, want only the newer", got)
	}
}

// SessionStore is the scs session store a store provides.
type SessionStore interface {
	FindCtx(ctx context.Context, token string) ([]byte, bool, error)
	CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error
	DeleteCtx(ctx context.Context, token string) error
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// TestSessions runs the session store contract. newStore must return an
// empty, migrated store checking expiry against clk each time it is called.
func TestSessions(t *testing.T, newStore func(t *testing.T, clk clock.Clock) SessionStore) {
	now := time.UnixMilli(T0)
	s := newStore(t, clock.NewFake(now))
	ctx := t.Context()
	find := func(token string) ([]byte, bool) {
		t.Helper()
		b, found, err := s.FindCtx(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return b, found
	}
	if err := s.CommitCtx(ctx, "a", []byte("one"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitCtx(ctx, "old", []byte("x"), now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if b, found := find("a"); !found || string(b) != "one" {
		t.Errorf("Find(a) = %q, %v", b, found)
	}
	if _, found := find("old"); found {
		t.Error("an expired session is found")
	}
	if _, found := find("missing"); found {
		t.Error("a missing session is found")
	}
	if err := s.CommitCtx(ctx, "a", []byte("two"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b, _ := find("a"); string(b) != "two" {
		t.Errorf("after a second Commit, Find(a) = %q, want two", b)
	}
	if n, err := s.DeleteExpired(ctx, now); n != 1 || err != nil {
		t.Errorf("DeleteExpired = %d, %v, want 1", n, err)
	}
	if err := s.DeleteCtx(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, found := find("a"); found {
		t.Error("a deleted session is found")
	}
	if err := s.DeleteCtx(ctx, "a"); err != nil {
		t.Errorf("deleting a missing session = %v, want nil", err)
	}
}
