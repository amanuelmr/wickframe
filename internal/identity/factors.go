// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Errors of the sign-in methods beyond the password.
var (
	// ErrNoAccount is an OpenID Connect sign-in of an identity linked to no
	// user, when users are not made on first sign-in.
	ErrNoAccount      = errors.New("no account is linked to this identity")
	ErrIdentityTaken  = errors.New("the identity is linked to an account already")
	ErrPasskeyTaken   = errors.New("the passkey is registered already")
	ErrPasskeyCloned  = errors.New("the passkey's signature counter went back, as a cloned one's does")
	ErrBadCode        = errors.New("wrong or used code")
	ErrTOTPEnabled    = errors.New("an authenticator app is set up already")
	ErrTOTPNotStarted = errors.New("start setting up an authenticator app first")
	ErrTOTPDisabled   = errors.New("no authenticator app is set up")
)

// MaxPasskeyName is the longest passkey name, in characters.
const MaxPasskeyName = 64

// OIDCIdentity is a user's account at an OpenID Connect issuer, which the
// issuer and subject identify (FR-USER-03).
type OIDCIdentity struct {
	ID        id.ID
	User      id.ID
	Issuer    string
	Subject   string
	Email     string // as the issuer said at linking, only shown
	CreatedAt int64
}

// Passkey is a WebAuthn credential of a user's (FR-USER-04). Credential is
// opaque here: the WebAuthn library's record of it.
type Passkey struct {
	ID           id.ID
	User         id.ID
	CredentialID []byte
	Credential   []byte
	SignCount    uint32
	Name         string
	CreatedAt    int64
	LastUsedAt   int64 // 0 for never
}

// TOTP is a user's authenticator app: a secret sealed with the secret key,
// and the newest time step accepted, so no code works twice.
type TOTP struct {
	User      id.ID
	Secret    string
	Enabled   bool
	LastStep  int64
	UpdatedAt int64
}

// FactorRepository stores the sign-in methods beyond the password.
type FactorRepository interface {
	// OIDCIdentity returns an issuer's subject's identity, or ErrNotFound.
	OIDCIdentity(ctx context.Context, issuer, subject string) (OIDCIdentity, error)
	// OIDCIdentities returns a user's identities, oldest first.
	OIDCIdentities(ctx context.Context, user id.ID) ([]OIDCIdentity, error)
	// AddOIDCIdentity stores an identity, or returns ErrIdentityTaken.
	AddOIDCIdentity(ctx context.Context, oi OIDCIdentity) error
	// CreateOIDCUser stores a new user without a password and their
	// identity, together. It returns ErrNameTaken or ErrIdentityTaken.
	CreateOIDCUser(ctx context.Context, u User, oi OIDCIdentity) error
	// DeleteOIDCIdentity deletes a user's identity, or returns ErrNotFound.
	DeleteOIDCIdentity(ctx context.Context, user, identity id.ID) error

	// Passkeys returns a user's passkeys, oldest first.
	Passkeys(ctx context.Context, user id.ID) ([]Passkey, error)
	// PasskeyByCredential returns the passkey with a credential ID, or
	// ErrNotFound.
	PasskeyByCredential(ctx context.Context, credentialID []byte) (Passkey, error)
	// AddPasskey stores a passkey, or returns ErrPasskeyTaken.
	AddPasskey(ctx context.Context, p Passkey) error
	// UsePasskey stores p's sign count, credential and last use if its stored
	// count is still previous, or returns ErrNotFound.
	UsePasskey(ctx context.Context, p Passkey, previous uint32) error
	// RenamePasskey renames a user's passkey, or returns ErrNotFound.
	RenamePasskey(ctx context.Context, user, passkey id.ID, name string) error
	// DeletePasskey deletes a user's passkey, or returns ErrNotFound.
	DeletePasskey(ctx context.Context, user, passkey id.ID) error

	// TOTP returns a user's authenticator app, or ErrNotFound.
	TOTP(ctx context.Context, user id.ID) (TOTP, error)
	// SetTOTP stores a user's authenticator app, replacing any.
	SetTOTP(ctx context.Context, t TOTP) error
	// UseTOTPStep records step as the user's newest accepted, atomically,
	// and reports false if it is not newer than the one recorded.
	UseTOTPStep(ctx context.Context, user id.ID, step int64) (bool, error)
	// DeleteTOTP deletes a user's authenticator app and recovery codes.
	DeleteTOTP(ctx context.Context, user id.ID) error
	// SetRecoveryCodes replaces a user's recovery codes with ones of these
	// SHA-256 hashes.
	SetRecoveryCodes(ctx context.Context, user id.ID, hashes [][]byte, at int64) error
	// UseRecoveryCode marks a user's unused code of a hash used, atomically,
	// and reports whether there was one.
	UseRecoveryCode(ctx context.Context, user id.ID, hash []byte, at int64) (bool, error)
	// RecoveryCodesLeft counts a user's unused recovery codes.
	RecoveryCodesLeft(ctx context.Context, user id.ID) (int, error)
}

// OIDCClaims are what a verified ID token says of who signed in.
type OIDCClaims struct {
	Issuer, Subject   string
	Email             string
	EmailVerified     bool
	PreferredUsername string
}

// OIDCPolicy says whether an identity linked to no user gets one.
type OIDCPolicy struct {
	CreateUsers bool
	// AllowedDomains, when set, limit new users to verified emails at these
	// domains.
	AllowedDomains []string
}

// SignInOIDC returns the active user linked to an identity. An identity
// linked to none gets a new member if policy allows, or ErrNoAccount. It never
// links by email: an issuer's email is not proof of owning an account here.
func (s *Service) SignInOIDC(ctx context.Context, c OIDCClaims, policy OIDCPolicy) (User, bool, error) {
	oi, err := s.repo.OIDCIdentity(ctx, c.Issuer, c.Subject)
	switch {
	case err == nil:
		u, err := s.repo.User(ctx, oi.User)
		if err != nil || u.Status != StatusActive {
			return User{}, false, cmpErr(err, ErrNoAccount)
		}
		return u, false, nil
	case !errors.Is(err, ErrNotFound):
		return User{}, false, fmt.Errorf("oidc sign-in: %w", err)
	case !policy.allows(c):
		return User{}, false, ErrNoAccount
	}
	now := s.clock.Now()
	base := oidcUsername(c)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			suffix := "-" + strconv.Itoa(n)
			name = base[:min(len(base), MaxUsername-len(suffix))] + suffix
		}
		u := User{ID: id.New(now), Username: name, Role: RoleMember, Status: StatusActive, Epoch: 1, Version: 1, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli()}
		err := s.repo.CreateOIDCUser(ctx, u, s.newIdentity(u.ID, c))
		switch {
		case err == nil:
			return u, true, nil
		case errors.Is(err, ErrNameTaken) && n < 100:
			continue
		case errors.Is(err, ErrIdentityTaken):
			// Made by a sign-in at the same moment.
			return s.SignInOIDC(ctx, c, OIDCPolicy{})
		}
		return User{}, false, fmt.Errorf("oidc sign-in: %w", err)
	}
}

func (p OIDCPolicy) allows(c OIDCClaims) bool {
	if !p.CreateUsers {
		return false
	}
	if len(p.AllowedDomains) == 0 {
		return true
	}
	at := strings.LastIndexByte(c.Email, '@')
	if !c.EmailVerified || at < 0 {
		return false
	}
	domain := strings.ToLower(c.Email[at+1:])
	for _, d := range p.AllowedDomains {
		if strings.EqualFold(strings.TrimSpace(d), domain) {
			return true
		}
	}
	return false
}

// oidcUsername makes a valid username from an identity's preferred username
// or email.
func oidcUsername(c OIDCClaims) string {
	name := c.PreferredUsername
	if name == "" {
		name, _, _ = strings.Cut(c.Email, "@")
	}
	var b strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if out := b.String(); out != "" {
		return out[:min(len(out), MaxUsername)]
	}
	return "user"
}

func (s *Service) newIdentity(user id.ID, c OIDCClaims) OIDCIdentity {
	now := s.clock.Now()
	return OIDCIdentity{ID: id.New(now), User: user, Issuer: c.Issuer, Subject: c.Subject, Email: c.Email, CreatedAt: now.UnixMilli()}
}

// LinkOIDC links an identity to actor, who is signed in. It returns
// ErrIdentityTaken if the identity is linked already, to them or anyone.
func (s *Service) LinkOIDC(ctx context.Context, actor User, c OIDCClaims) (OIDCIdentity, error) {
	oi := s.newIdentity(actor.ID, c)
	if err := s.repo.AddOIDCIdentity(ctx, oi); err != nil {
		return OIDCIdentity{}, fmt.Errorf("link identity: %w", err)
	}
	return oi, nil
}

// AdminLinkOIDC links an issuer's subject to a user, for an admin.
func (s *Service) AdminLinkOIDC(ctx context.Context, actor User, user id.ID, issuer, subject string) (OIDCIdentity, error) {
	if actor.Role != RoleAdmin {
		return OIDCIdentity{}, ErrForbidden
	}
	if issuer == "" || subject == "" {
		return OIDCIdentity{}, &ValidationError{Field: "body.subject", Message: "the issuer and subject are required"}
	}
	u, err := s.repo.User(ctx, user)
	if err != nil {
		return OIDCIdentity{}, fmt.Errorf("link identity: %w", err)
	}
	if u.Status != StatusActive {
		return OIDCIdentity{}, ErrNotFound
	}
	return s.LinkOIDC(ctx, u, OIDCClaims{Issuer: issuer, Subject: subject})
}

// OIDCIdentities returns actor's identities.
func (s *Service) OIDCIdentities(ctx context.Context, actor User) ([]OIDCIdentity, error) {
	out, err := s.repo.OIDCIdentities(ctx, actor.ID)
	if err != nil {
		return nil, fmt.Errorf("identities: %w", err)
	}
	return out, nil
}

// UnlinkOIDC unlinks one of actor's identities.
func (s *Service) UnlinkOIDC(ctx context.Context, actor User, identity id.ID) error {
	if err := s.repo.DeleteOIDCIdentity(ctx, actor.ID, identity); err != nil {
		return fmt.Errorf("unlink identity %s: %w", identity, err)
	}
	return nil
}

// Passkeys returns actor's passkeys.
func (s *Service) Passkeys(ctx context.Context, actor User) ([]Passkey, error) {
	out, err := s.repo.Passkeys(ctx, actor.ID)
	if err != nil {
		return nil, fmt.Errorf("passkeys: %w", err)
	}
	return out, nil
}

// AddPasskey stores a passkey actor has registered.
func (s *Service) AddPasskey(ctx context.Context, actor User, credentialID, credential []byte, signCount uint32, name string) (Passkey, error) {
	if err := validPasskeyName(name); err != nil {
		return Passkey{}, err
	}
	now := s.clock.Now()
	p := Passkey{ID: id.New(now), User: actor.ID, CredentialID: credentialID, Credential: credential, SignCount: signCount, Name: name, CreatedAt: now.UnixMilli()}
	if err := s.repo.AddPasskey(ctx, p); err != nil {
		return Passkey{}, fmt.Errorf("add passkey: %w", err)
	}
	return p, nil
}

// PasskeyUser returns the active user of a credential ID and their passkey,
// or ErrNotFound.
func (s *Service) PasskeyUser(ctx context.Context, credentialID []byte) (User, Passkey, error) {
	p, err := s.repo.PasskeyByCredential(ctx, credentialID)
	if err != nil {
		return User{}, Passkey{}, fmt.Errorf("passkey: %w", err)
	}
	u, err := s.repo.User(ctx, p.User)
	if err != nil || u.Status != StatusActive {
		return User{}, Passkey{}, cmpErr(err, ErrNotFound)
	}
	return u, p, nil
}

// UsePasskey records a sign-in with p, which the authenticator reported
// signCount for. A counter that does not go up, once either count is not 0,
// is a clone's (WebAuthn §6.1.1): the sign-in fails with ErrPasskeyCloned.
func (s *Service) UsePasskey(ctx context.Context, p Passkey, signCount uint32, credential []byte) error {
	if (signCount != 0 || p.SignCount != 0) && signCount <= p.SignCount {
		return ErrPasskeyCloned
	}
	previous := p.SignCount
	p.SignCount, p.Credential, p.LastUsedAt = signCount, credential, s.clock.Now().UnixMilli()
	err := s.repo.UsePasskey(ctx, p, previous)
	if errors.Is(err, ErrNotFound) {
		// Another sign-in used the same count meanwhile.
		return ErrPasskeyCloned
	}
	if err != nil {
		return fmt.Errorf("use passkey %s: %w", p.ID, err)
	}
	return nil
}

// RenamePasskey renames one of actor's passkeys.
func (s *Service) RenamePasskey(ctx context.Context, actor User, passkey id.ID, name string) error {
	if err := validPasskeyName(name); err != nil {
		return err
	}
	if err := s.repo.RenamePasskey(ctx, actor.ID, passkey, name); err != nil {
		return fmt.Errorf("rename passkey %s: %w", passkey, err)
	}
	return nil
}

// RemovePasskey revokes one of actor's passkeys.
func (s *Service) RemovePasskey(ctx context.Context, actor User, passkey id.ID) error {
	if err := s.repo.DeletePasskey(ctx, actor.ID, passkey); err != nil {
		return fmt.Errorf("remove passkey %s: %w", passkey, err)
	}
	return nil
}

func validPasskeyName(name string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(name)); n == 0 || n > MaxPasskeyName {
		return &ValidationError{Field: "body.name", Message: fmt.Sprintf("must be 1 to %d characters", MaxPasskeyName)}
	}
	return nil
}

func cmpErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}
