// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Scope is what an API token may do (09-api §6).
type Scope string

// Scopes.
const (
	ScopeRead   Scope = "read"
	ScopeWrite  Scope = "write"
	ScopeAlerts Scope = "alerts"
	ScopeAdmin  Scope = "admin"
)

// Scopes are every scope, in order.
var Scopes = []Scope{ScopeRead, ScopeWrite, ScopeAlerts, ScopeAdmin}

// MaxTokenName is the longest token name, in characters.
const MaxTokenName = 80

// tokenUseEvery is how often a token's last use is stored, at most.
const tokenUseEvery = time.Minute

// Token is an API token (03 §5). Its secret is shown once, when it is made;
// only its SHA-256 is stored.
type Token struct {
	ID        id.ID
	User      id.ID
	Name      string
	Scopes    []Scope
	CreatedAt int64 // Unix ms UTC
	ExpiresAt int64 // 0 for never
	LastUsed  int64 // 0 for never
}

// TokenRepository stores API tokens.
type TokenRepository interface {
	// CreateToken stores a new token with the SHA-256 of its secret.
	CreateToken(ctx context.Context, t Token, hash []byte) error
	// Tokens returns a user's tokens that are not revoked, newest first.
	Tokens(ctx context.Context, user id.ID) ([]Token, error)
	// Token returns a token that is not revoked and its hash, or ErrNotFound.
	Token(ctx context.Context, token id.ID) (Token, []byte, error)
	// RevokeToken revokes one of a user's tokens, or returns ErrNotFound.
	RevokeToken(ctx context.Context, user, token id.ID, at int64) error
	// UseToken stores when a token was last used.
	UseToken(ctx context.Context, token id.ID, at int64) error
}

// CreateToken makes an API token for actor with scopes, expiring at expiresAt
// (Unix ms, or 0 for never), and returns it with the secret token string, which
// is never available again.
func (s *Service) CreateToken(ctx context.Context, actor User, name string, scopes []Scope, expiresAt int64) (Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxTokenName {
		return Token{}, "", &ValidationError{Field: "body.name", Message: fmt.Sprintf("must be 1 to %d characters", MaxTokenName)}
	}
	if len(scopes) == 0 {
		return Token{}, "", &ValidationError{Field: "body.scopes", Message: "must name at least one scope"}
	}
	for _, sc := range scopes {
		if !slices.Contains(Scopes, sc) {
			return Token{}, "", &ValidationError{Field: "body.scopes", Message: "must be read, write, alerts or admin"}
		}
	}
	if slices.Contains(scopes, ScopeAdmin) && actor.Role != RoleAdmin {
		return Token{}, "", ErrForbidden
	}
	now := s.clock.Now()
	if expiresAt != 0 && expiresAt <= now.UnixMilli() {
		return Token{}, "", &ValidationError{Field: "body.expiresAt", Message: "must be in the future"}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Token{}, "", fmt.Errorf("token secret: %w", err)
	}
	t := Token{
		ID: id.New(now), User: actor.ID, Name: name, Scopes: sortedScopes(scopes),
		CreatedAt: now.UnixMilli(), ExpiresAt: expiresAt,
	}
	raw := base64.RawURLEncoding.EncodeToString(secret)
	sum := sha256.Sum256([]byte(raw))
	if err := s.repo.CreateToken(ctx, t, sum[:]); err != nil {
		return Token{}, "", fmt.Errorf("create token: %w", err)
	}
	return t, "wf_" + hex.EncodeToString(t.ID[:]) + "_" + raw, nil
}

// Tokens returns actor's tokens.
func (s *Service) Tokens(ctx context.Context, actor User) ([]Token, error) {
	ts, err := s.repo.Tokens(ctx, actor.ID)
	if err != nil {
		return nil, fmt.Errorf("tokens: %w", err)
	}
	return ts, nil
}

// RevokeToken revokes one of actor's tokens at once.
func (s *Service) RevokeToken(ctx context.Context, actor User, token id.ID) error {
	if err := s.repo.RevokeToken(ctx, actor.ID, token, s.clock.Now().UnixMilli()); err != nil {
		return fmt.Errorf("revoke token %s: %w", token, err)
	}
	return nil
}

// TokenPrincipal returns the active user a token string belongs to and the
// scopes it grants, or ErrNotFound if it is malformed, unknown, revoked or
// expired. The admin scope grants nothing once its user is no longer an
// admin.
func (s *Service) TokenPrincipal(ctx context.Context, raw string) (User, []Scope, error) {
	tid, secret, ok := parseToken(raw)
	if !ok {
		return User{}, nil, ErrNotFound
	}
	t, hash, err := s.repo.Token(ctx, tid)
	if err != nil {
		return User{}, nil, fmt.Errorf("token: %w", err)
	}
	sum := sha256.Sum256([]byte(secret))
	now := s.clock.Now().UnixMilli()
	if subtle.ConstantTimeCompare(sum[:], hash) != 1 || t.ExpiresAt != 0 && t.ExpiresAt <= now {
		return User{}, nil, ErrNotFound
	}
	u, err := s.repo.User(ctx, t.User)
	if err != nil {
		return User{}, nil, fmt.Errorf("token user: %w", err)
	}
	if u.Status != StatusActive {
		return User{}, nil, ErrNotFound
	}
	if now-t.LastUsed >= tokenUseEvery.Milliseconds() {
		if err := s.repo.UseToken(ctx, t.ID, now); err != nil {
			return User{}, nil, fmt.Errorf("use token: %w", err)
		}
	}
	scopes := t.Scopes
	if u.Role != RoleAdmin {
		scopes = slices.DeleteFunc(slices.Clone(scopes), func(sc Scope) bool { return sc == ScopeAdmin })
	}
	return u, scopes, nil
}

// parseToken splits wf_<id in hex>_<secret>. The secret is base64url, so it
// may hold '_' itself.
func parseToken(raw string) (id.ID, string, bool) {
	rest, ok := strings.CutPrefix(raw, "wf_")
	if !ok {
		return id.ID{}, "", false
	}
	h, secret, ok := strings.Cut(rest, "_")
	b, err := hex.DecodeString(h)
	if !ok || err != nil || len(b) != len(id.ID{}) || secret == "" {
		return id.ID{}, "", false
	}
	return id.ID(b), secret, true
}

// sortedScopes returns scopes once each, in the order of Scopes.
func sortedScopes(scopes []Scope) []Scope {
	var out []Scope
	for _, sc := range Scopes {
		if slices.Contains(scopes, sc) {
			out = append(out, sc)
		}
	}
	return out
}
