// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

// User implements identity.Repository.
func (s *Store) User(ctx context.Context, user id.ID) (identity.User, error) {
	r, err := s.q.GetUser(ctx, uuid(user))
	if err != nil {
		return identity.User{}, fmt.Errorf("user %s: %w", user, noUser(err))
	}
	return toUser(db.User{ID: r.ID, Username: r.Username, Role: r.Role, Status: r.Status, Epoch: r.Epoch, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}), nil
}

// UserByName implements identity.Repository.
func (s *Store) UserByName(ctx context.Context, key string) (identity.User, identity.Password, error) {
	r, err := s.q.GetUserByName(ctx, key)
	if err != nil {
		return identity.User{}, identity.Password{}, fmt.Errorf("user %q: %w", key, noUser(err))
	}
	u := toUser(db.User{ID: r.ID, Username: r.Username, Role: r.Role, Status: r.Status, Epoch: r.Epoch, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	return u, identity.Password{Hash: r.Hash, Failures: r.Failures, LockedUntil: r.LockedUntil}, nil
}

// Users implements identity.Repository.
func (s *Store) Users(ctx context.Context) ([]identity.User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("users: %w", err)
	}
	out := make([]identity.User, len(rows))
	for i, r := range rows {
		out[i] = toUser(db.User{ID: r.ID, Username: r.Username, Role: r.Role, Status: r.Status, Epoch: r.Epoch, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}

// Admins implements identity.Repository.
func (s *Store) Admins(ctx context.Context) (int, error) {
	n, err := s.q.CountAdmins(ctx)
	if err != nil {
		return 0, fmt.Errorf("count admins: %w", err)
	}
	return int(n), nil
}

// CreateUser implements identity.Repository.
func (s *Store) CreateUser(ctx context.Context, u identity.User, hash string) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkUsername(ctx, q, u); err != nil {
			return err
		}
		err := q.InsertUser(ctx, db.InsertUserParams{
			ID: uuid(u.ID), Username: u.Username, UsernameKey: identity.UsernameKey(u.Username), Role: string(u.Role), Status: string(u.Status),
			Epoch: u.Epoch, Version: u.Version, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
		})
		if err != nil {
			return err
		}
		return q.SetPassword(ctx, db.SetPasswordParams{UserID: uuid(u.ID), Hash: hash, UpdatedAt: u.UpdatedAt})
	})
}

// ClaimUser implements identity.Repository.
func (s *Store) ClaimUser(ctx context.Context, u identity.User, hash string) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkUsername(ctx, q, u); err != nil {
			return err
		}
		n, err := q.ClaimUser(ctx, db.ClaimUserParams{
			Username: u.Username, UsernameKey: identity.UsernameKey(u.Username), Role: string(u.Role),
			Epoch: u.Epoch, Version: u.Version, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt, ID: uuid(u.ID),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return identity.ErrSetupDone
		}
		return q.SetPassword(ctx, db.SetPasswordParams{UserID: uuid(u.ID), Hash: hash, UpdatedAt: u.UpdatedAt})
	})
}

// UpdateUser implements identity.Repository.
func (s *Store) UpdateUser(ctx context.Context, u identity.User, expected int32) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpdateUser(ctx, db.UpdateUserParams{
			Role: string(u.Role), Status: string(u.Status), Epoch: u.Epoch, Version: u.Version, UpdatedAt: u.UpdatedAt,
			ID: uuid(u.ID), Expected: expected,
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.UserExists(ctx, uuid(u.ID)); err != nil || exists == 0 {
			return cmpErr(err, identity.ErrNotFound)
		}
		return identity.ErrVersionMismatch
	})
}

// SetPassword implements identity.Repository.
func (s *Store) SetPassword(ctx context.Context, user id.ID, hash string, at int64) error {
	if err := s.q.SetPassword(ctx, db.SetPasswordParams{UserID: uuid(user), Hash: hash, UpdatedAt: at}); err != nil {
		return fmt.Errorf("set password %s: %w", user, err)
	}
	return nil
}

// RecordFailure implements identity.Repository.
func (s *Store) RecordFailure(ctx context.Context, user id.ID) (int32, error) {
	n, err := s.q.RecordFailure(ctx, uuid(user))
	if err != nil {
		return 0, fmt.Errorf("record failure %s: %w", user, err)
	}
	return n, nil
}

// Lock implements identity.Repository.
func (s *Store) Lock(ctx context.Context, user id.ID, until int64) error {
	if err := s.q.Lock(ctx, db.LockParams{Until: until, UserID: uuid(user)}); err != nil {
		return fmt.Errorf("lock %s: %w", user, err)
	}
	return nil
}

func checkUsername(ctx context.Context, q *db.Queries, u identity.User) error {
	n, err := q.UsernameTaken(ctx, db.UsernameTakenParams{UsernameKey: identity.UsernameKey(u.Username), ID: uuid(u.ID)})
	if err != nil {
		return err
	}
	if n > 0 {
		return identity.ErrNameTaken
	}
	return nil
}

func toUser(r db.User) identity.User {
	return identity.User{
		ID: r.ID.Bytes, Username: r.Username, Role: identity.Role(r.Role), Status: identity.Status(r.Status),
		Epoch: r.Epoch, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func noUser(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.ErrNotFound
	}
	return err
}

// cmpErr returns err if it is set, and otherwise fallback.
func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// Sessions returns the scs session store on s, checking expiry against clk.
func (s *Store) Sessions(clk clock.Clock) *Sessions { return &Sessions{s, clk} }

// Sessions is the scs session store (scs.CtxStore).
type Sessions struct {
	s     *Store
	clock clock.Clock
}

// FindCtx returns a session's data, or found false if it is missing or expired.
func (ss *Sessions) FindCtx(ctx context.Context, token string) ([]byte, bool, error) {
	b, err := ss.s.q.FindSession(ctx, db.FindSessionParams{Token: token, Now: ss.clock.Now().UnixMilli()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("find session: %w", err)
	}
	return b, true, nil
}

// CommitCtx stores a session until expiry.
func (ss *Sessions) CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error {
	if err := ss.s.q.CommitSession(ctx, db.CommitSessionParams{Token: token, Data: b, Expiry: expiry.UnixMilli()}); err != nil {
		return fmt.Errorf("commit session: %w", err)
	}
	return nil
}

// DeleteCtx deletes a session.
func (ss *Sessions) DeleteCtx(ctx context.Context, token string) error {
	if err := ss.s.q.DeleteSession(ctx, token); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// Find is FindCtx without a context.
func (ss *Sessions) Find(token string) ([]byte, bool, error) {
	return ss.FindCtx(context.Background(), token)
}

// Commit is CommitCtx without a context.
func (ss *Sessions) Commit(token string, b []byte, expiry time.Time) error {
	return ss.CommitCtx(context.Background(), token, b, expiry)
}

// Delete is DeleteCtx without a context.
func (ss *Sessions) Delete(token string) error { return ss.DeleteCtx(context.Background(), token) }

// DeleteExpired deletes the sessions expired at now and returns how many.
func (ss *Sessions) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	n, err := ss.s.q.DeleteExpiredSessions(ctx, now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return n, nil
}
