// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

// CreateToken implements identity.TokenRepository.
func (s *Store) CreateToken(ctx context.Context, t identity.Token, hash []byte) error {
	err := s.w.InsertToken(ctx, db.InsertTokenParams{
		ID: t.ID[:], UserID: t.User[:], Name: t.Name, Hash: hash, Scopes: joinScopes(t.Scopes),
		ExpiresAt: t.ExpiresAt, CreatedAt: t.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("create token %s: %w", t.ID, err)
	}
	return nil
}

// Tokens implements identity.TokenRepository.
func (s *Store) Tokens(ctx context.Context, user id.ID) ([]identity.Token, error) {
	rows, err := s.r.ListTokens(ctx, user[:])
	if err != nil {
		return nil, fmt.Errorf("tokens of %s: %w", user, err)
	}
	out := make([]identity.Token, len(rows))
	for i, r := range rows {
		out[i] = identity.Token{
			ID: id.ID(r.ID), User: id.ID(r.UserID), Name: r.Name, Scopes: splitScopes(r.Scopes),
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, LastUsed: r.LastUsedAt,
		}
	}
	return out, nil
}

// Token implements identity.TokenRepository.
func (s *Store) Token(ctx context.Context, token id.ID) (identity.Token, []byte, error) {
	r, err := s.r.GetToken(ctx, token[:])
	if err != nil {
		return identity.Token{}, nil, fmt.Errorf("token %s: %w", token, noUser(err))
	}
	return identity.Token{
		ID: id.ID(r.ID), User: id.ID(r.UserID), Name: r.Name, Scopes: splitScopes(r.Scopes),
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, LastUsed: r.LastUsedAt,
	}, r.Hash, nil
}

// RevokeToken implements identity.TokenRepository.
func (s *Store) RevokeToken(ctx context.Context, user, token id.ID, at int64) error {
	n, err := s.w.RevokeToken(ctx, db.RevokeTokenParams{At: at, ID: token[:], UserID: user[:]})
	if err != nil {
		return fmt.Errorf("revoke token %s: %w", token, err)
	}
	if n == 0 {
		return identity.ErrNotFound
	}
	return nil
}

// UseToken implements identity.TokenRepository.
func (s *Store) UseToken(ctx context.Context, token id.ID, at int64) error {
	if err := s.w.UseToken(ctx, db.UseTokenParams{At: at, ID: token[:]}); err != nil {
		return fmt.Errorf("use token %s: %w", token, err)
	}
	return nil
}

func joinScopes(scopes []identity.Scope) string {
	s := make([]string, len(scopes))
	for i, sc := range scopes {
		s[i] = string(sc)
	}
	return strings.Join(s, ",")
}

func splitScopes(s string) []identity.Scope {
	var out []identity.Scope
	for sc := range strings.SplitSeq(s, ",") {
		out = append(out, identity.Scope(sc))
	}
	return out
}
