// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

// OIDCIdentity implements identity.FactorRepository.
func (s *Store) OIDCIdentity(ctx context.Context, issuer, subject string) (identity.OIDCIdentity, error) {
	r, err := s.r.GetOIDCIdentity(ctx, db.GetOIDCIdentityParams{Issuer: issuer, Subject: subject})
	if err != nil {
		return identity.OIDCIdentity{}, fmt.Errorf("identity at %s: %w", issuer, noUser(err))
	}
	return toIdentity(r), nil
}

// OIDCIdentities implements identity.FactorRepository.
func (s *Store) OIDCIdentities(ctx context.Context, user id.ID) ([]identity.OIDCIdentity, error) {
	rows, err := s.r.ListOIDCIdentities(ctx, user[:])
	if err != nil {
		return nil, fmt.Errorf("identities of %s: %w", user, err)
	}
	out := make([]identity.OIDCIdentity, len(rows))
	for i, r := range rows {
		out[i] = toIdentity(r)
	}
	return out, nil
}

// AddOIDCIdentity implements identity.FactorRepository.
func (s *Store) AddOIDCIdentity(ctx context.Context, oi identity.OIDCIdentity) error {
	return s.inTx(ctx, func(q *db.Queries) error { return addIdentity(ctx, q, oi) })
}

// CreateOIDCUser implements identity.FactorRepository.
func (s *Store) CreateOIDCUser(ctx context.Context, u identity.User, oi identity.OIDCIdentity) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkUsername(ctx, q, u); err != nil {
			return err
		}
		err := q.InsertUser(ctx, db.InsertUserParams{
			ID: u.ID[:], Username: u.Username, UsernameKey: identity.UsernameKey(u.Username), Role: string(u.Role), Status: string(u.Status),
			Epoch: int64(u.Epoch), Version: int64(u.Version), CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
		})
		if err != nil {
			return err
		}
		return addIdentity(ctx, q, oi)
	})
}

func addIdentity(ctx context.Context, q *db.Queries, oi identity.OIDCIdentity) error {
	n, err := q.CountOIDCIdentities(ctx, db.CountOIDCIdentitiesParams{Issuer: oi.Issuer, Subject: oi.Subject})
	if err != nil {
		return err
	}
	if n > 0 {
		return identity.ErrIdentityTaken
	}
	return q.InsertOIDCIdentity(ctx, db.InsertOIDCIdentityParams{
		ID: oi.ID[:], UserID: oi.User[:], Issuer: oi.Issuer, Subject: oi.Subject, Email: oi.Email, CreatedAt: oi.CreatedAt,
	})
}

// DeleteOIDCIdentity implements identity.FactorRepository.
func (s *Store) DeleteOIDCIdentity(ctx context.Context, user, oi id.ID) error {
	n, err := s.w.DeleteOIDCIdentity(ctx, db.DeleteOIDCIdentityParams{ID: oi[:], UserID: user[:]})
	return deleted(err, n, "delete identity "+oi.String())
}

// Passkeys implements identity.FactorRepository.
func (s *Store) Passkeys(ctx context.Context, user id.ID) ([]identity.Passkey, error) {
	rows, err := s.r.ListPasskeys(ctx, user[:])
	if err != nil {
		return nil, fmt.Errorf("passkeys of %s: %w", user, err)
	}
	out := make([]identity.Passkey, len(rows))
	for i, r := range rows {
		out[i] = toPasskey(r)
	}
	return out, nil
}

// PasskeyByCredential implements identity.FactorRepository.
func (s *Store) PasskeyByCredential(ctx context.Context, credentialID []byte) (identity.Passkey, error) {
	r, err := s.r.GetPasskeyByCredential(ctx, credentialID)
	if err != nil {
		return identity.Passkey{}, fmt.Errorf("passkey: %w", noUser(err))
	}
	return toPasskey(r), nil
}

// AddPasskey implements identity.FactorRepository.
func (s *Store) AddPasskey(ctx context.Context, p identity.Passkey) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.CountPasskeysByCredential(ctx, p.CredentialID)
		if err != nil {
			return err
		}
		if n > 0 {
			return identity.ErrPasskeyTaken
		}
		return q.InsertPasskey(ctx, db.InsertPasskeyParams{
			ID: p.ID[:], UserID: p.User[:], CredentialID: p.CredentialID, Credential: string(p.Credential),
			SignCount: int64(p.SignCount), Name: p.Name, CreatedAt: p.CreatedAt,
		})
	})
}

// UsePasskey implements identity.FactorRepository.
func (s *Store) UsePasskey(ctx context.Context, p identity.Passkey, previous uint32) error {
	n, err := s.w.UsePasskey(ctx, db.UsePasskeyParams{
		SignCount: int64(p.SignCount), Credential: string(p.Credential), At: p.LastUsedAt, ID: p.ID[:], Previous: int64(previous),
	})
	return deleted(err, n, "use passkey "+p.ID.String())
}

// RenamePasskey implements identity.FactorRepository.
func (s *Store) RenamePasskey(ctx context.Context, user, passkey id.ID, name string) error {
	n, err := s.w.RenamePasskey(ctx, db.RenamePasskeyParams{Name: name, ID: passkey[:], UserID: user[:]})
	return deleted(err, n, "rename passkey "+passkey.String())
}

// DeletePasskey implements identity.FactorRepository.
func (s *Store) DeletePasskey(ctx context.Context, user, passkey id.ID) error {
	n, err := s.w.DeletePasskey(ctx, db.DeletePasskeyParams{ID: passkey[:], UserID: user[:]})
	return deleted(err, n, "delete passkey "+passkey.String())
}

// TOTP implements identity.FactorRepository.
func (s *Store) TOTP(ctx context.Context, user id.ID) (identity.TOTP, error) {
	r, err := s.r.GetTOTP(ctx, user[:])
	if err != nil {
		return identity.TOTP{}, fmt.Errorf("totp of %s: %w", user, noUser(err))
	}
	return identity.TOTP{User: id.ID(r.UserID), Secret: r.Secret, Enabled: r.Enabled == 1, LastStep: r.LastStep, UpdatedAt: r.UpdatedAt}, nil
}

// SetTOTP implements identity.FactorRepository.
func (s *Store) SetTOTP(ctx context.Context, t identity.TOTP) error {
	enabled := int64(0)
	if t.Enabled {
		enabled = 1
	}
	err := s.w.SetTOTP(ctx, db.SetTOTPParams{UserID: t.User[:], Secret: t.Secret, Enabled: enabled, LastStep: t.LastStep, UpdatedAt: t.UpdatedAt})
	if err != nil {
		return fmt.Errorf("set totp of %s: %w", t.User, err)
	}
	return nil
}

// UseTOTPStep implements identity.FactorRepository.
func (s *Store) UseTOTPStep(ctx context.Context, user id.ID, step int64) (bool, error) {
	n, err := s.w.UseTOTPStep(ctx, db.UseTOTPStepParams{Step: step, UserID: user[:]})
	if err != nil {
		return false, fmt.Errorf("use totp step of %s: %w", user, err)
	}
	return n == 1, nil
}

// DeleteTOTP implements identity.FactorRepository.
func (s *Store) DeleteTOTP(ctx context.Context, user id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := q.DeleteRecoveryCodes(ctx, user[:]); err != nil {
			return err
		}
		return q.DeleteTOTP(ctx, user[:])
	})
}

// SetRecoveryCodes implements identity.FactorRepository.
func (s *Store) SetRecoveryCodes(ctx context.Context, user id.ID, hashes [][]byte, at int64) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := q.DeleteRecoveryCodes(ctx, user[:]); err != nil {
			return err
		}
		for _, h := range hashes {
			if err := q.InsertRecoveryCode(ctx, db.InsertRecoveryCodeParams{UserID: user[:], Hash: h, CreatedAt: at}); err != nil {
				return err
			}
		}
		return nil
	})
}

// UseRecoveryCode implements identity.FactorRepository.
func (s *Store) UseRecoveryCode(ctx context.Context, user id.ID, hash []byte, at int64) (bool, error) {
	n, err := s.w.UseRecoveryCode(ctx, db.UseRecoveryCodeParams{At: at, UserID: user[:], Hash: hash})
	if err != nil {
		return false, fmt.Errorf("use recovery code of %s: %w", user, err)
	}
	return n == 1, nil
}

// RecoveryCodesLeft implements identity.FactorRepository.
func (s *Store) RecoveryCodesLeft(ctx context.Context, user id.ID) (int, error) {
	n, err := s.r.CountRecoveryCodes(ctx, user[:])
	if err != nil {
		return 0, fmt.Errorf("recovery codes of %s: %w", user, err)
	}
	return int(n), nil
}

// deleted maps an update or delete of n rows to ErrNotFound when it touched
// none.
func deleted(err error, n int64, what string) error {
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", what, err)
	case n == 0:
		return identity.ErrNotFound
	}
	return nil
}

func toIdentity(r db.OidcIdentity) identity.OIDCIdentity {
	return identity.OIDCIdentity{ID: id.ID(r.ID), User: id.ID(r.UserID), Issuer: r.Issuer, Subject: r.Subject, Email: r.Email, CreatedAt: r.CreatedAt}
}

func toPasskey(r db.Passkey) identity.Passkey {
	return identity.Passkey{
		ID: id.ID(r.ID), User: id.ID(r.UserID), CredentialID: r.CredentialID, Credential: []byte(r.Credential),
		SignCount: uint32(r.SignCount), Name: r.Name, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, //nolint:gosec // stored from a uint32
	}
}
