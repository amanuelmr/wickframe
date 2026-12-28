// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238's default, which every authenticator app supports
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// TOTP parameters (RFC 6238): 30 s steps, 6 digits, HMAC-SHA-1, and a code of
// the step before or after also accepted, for clocks a little apart.
const (
	TOTPPeriod = 30
	totpDigits = 6
	totpSkew   = 1
	// RecoveryCodes is how many single-use recovery codes a user gets.
	RecoveryCodes = 10
)

var noPadding = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpBinding(user id.ID) secret.Binding {
	return secret.Binding{Table: "totp_credentials", Column: "secret", RowID: user.String()}
}

// totpCode is the code of a time step (RFC 4226 §5.3).
func totpCode(key []byte, step int64) string {
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// StartTOTP makes a new secret for actor's authenticator app, not yet
// enabled, and returns it in base32 and as an otpauth URI.
func (s *Service) StartTOTP(ctx context.Context, actor User) (string, string, error) {
	t, err := s.repo.TOTP(ctx, actor.ID)
	switch {
	case err == nil && t.Enabled:
		return "", "", ErrTOTPEnabled
	case err != nil && !errors.Is(err, ErrNotFound):
		return "", "", fmt.Errorf("start totp: %w", err)
	}
	key := make([]byte, 20)
	_, _ = rand.Read(key)
	t = TOTP{User: actor.ID, Secret: s.keys.Seal(key, totpBinding(actor.ID)), UpdatedAt: s.clock.Now().UnixMilli()}
	if err := s.repo.SetTOTP(ctx, t); err != nil {
		return "", "", fmt.Errorf("start totp: %w", err)
	}
	b32 := noPadding.EncodeToString(key)
	q := url.Values{"secret": {b32}, "issuer": {"Wickframe"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	uri := "otpauth://totp/" + url.PathEscape("Wickframe:"+actor.Username) + "?" + q.Encode()
	return b32, uri, nil
}

// EnableTOTP enables actor's authenticator app started with StartTOTP, given
// a code from it, and returns their new recovery codes.
func (s *Service) EnableTOTP(ctx context.Context, actor User, code string) ([]string, error) {
	t, err := s.repo.TOTP(ctx, actor.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, ErrTOTPNotStarted
	case err != nil:
		return nil, fmt.Errorf("enable totp: %w", err)
	case t.Enabled:
		return nil, ErrTOTPEnabled
	}
	if err := s.checkTOTP(ctx, t, code); err != nil {
		return nil, err
	}
	codes, err := s.newRecoveryCodes(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	// Read again, with the step checkTOTP took, so it stays used.
	if t, err = s.repo.TOTP(ctx, actor.ID); err != nil {
		return nil, fmt.Errorf("enable totp: %w", err)
	}
	t.Enabled, t.UpdatedAt = true, s.clock.Now().UnixMilli()
	if err := s.repo.SetTOTP(ctx, t); err != nil {
		return nil, fmt.Errorf("enable totp: %w", err)
	}
	return codes, nil
}

// DisableTOTP removes actor's authenticator app and recovery codes.
func (s *Service) DisableTOTP(ctx context.Context, actor User) error {
	if err := s.repo.DeleteTOTP(ctx, actor.ID); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	return nil
}

// TOTPState reports whether a user has an authenticator app enabled, and
// how many recovery codes they have left.
func (s *Service) TOTPState(ctx context.Context, user id.ID) (bool, int, error) {
	t, err := s.repo.TOTP(ctx, user)
	if errors.Is(err, ErrNotFound) || err == nil && !t.Enabled {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("totp state: %w", err)
	}
	left, err := s.repo.RecoveryCodesLeft(ctx, user)
	if err != nil {
		return false, 0, fmt.Errorf("totp state: %w", err)
	}
	return true, left, nil
}

// VerifyTOTP checks a code from a user's enabled authenticator app. A code
// of a step already accepted fails, so an overseen code cannot be replayed.
func (s *Service) VerifyTOTP(ctx context.Context, user id.ID, code string) error {
	t, err := s.repo.TOTP(ctx, user)
	if errors.Is(err, ErrNotFound) || err == nil && !t.Enabled {
		return ErrTOTPDisabled
	}
	if err != nil {
		return fmt.Errorf("verify totp: %w", err)
	}
	return s.checkTOTP(ctx, t, code)
}

func (s *Service) checkTOTP(ctx context.Context, t TOTP, code string) error {
	key, err := s.keys.Open(t.Secret, totpBinding(t.User))
	if err != nil {
		return fmt.Errorf("open totp secret: %w", err)
	}
	code = strings.ReplaceAll(code, " ", "")
	now := s.clock.Now().Unix() / TOTPPeriod
	match := int64(-1)
	for step := now - totpSkew; step <= now+totpSkew; step++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(key, step)), []byte(code)) == 1 {
			match = step
		}
	}
	if match < 0 || match <= t.LastStep {
		return ErrBadCode
	}
	ok, err := s.repo.UseTOTPStep(ctx, t.User, match)
	if err != nil {
		return fmt.Errorf("use totp step: %w", err)
	}
	if !ok {
		return ErrBadCode
	}
	return nil
}

// RegenerateRecoveryCodes replaces actor's recovery codes.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, actor User) ([]string, error) {
	if on, _, err := s.TOTPState(ctx, actor.ID); err != nil || !on {
		return nil, cmpErr(err, ErrTOTPDisabled)
	}
	return s.newRecoveryCodes(ctx, actor.ID)
}

// UseRecoveryCode spends one of a user's recovery codes in place of a code
// from their authenticator app.
func (s *Service) UseRecoveryCode(ctx context.Context, user id.ID, code string) error {
	if on, _, err := s.TOTPState(ctx, user); err != nil || !on {
		return cmpErr(err, ErrTOTPDisabled)
	}
	ok, err := s.repo.UseRecoveryCode(ctx, user, recoveryHash(code), s.clock.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("use recovery code: %w", err)
	}
	if !ok {
		return ErrBadCode
	}
	return nil
}

// newRecoveryCodes stores RecoveryCodes new codes of 80 random bits each,
// as hashes, and returns them as xxxx-xxxx-xxxx-xxxx.
func (s *Service) newRecoveryCodes(ctx context.Context, user id.ID) ([]string, error) {
	codes := make([]string, RecoveryCodes)
	hashes := make([][]byte, RecoveryCodes)
	for i := range codes {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		c := strings.ToLower(noPadding.EncodeToString(b))
		codes[i] = c[0:4] + "-" + c[4:8] + "-" + c[8:12] + "-" + c[12:16]
		hashes[i] = recoveryHash(codes[i])
	}
	if err := s.repo.SetRecoveryCodes(ctx, user, hashes, s.clock.Now().UnixMilli()); err != nil {
		return nil, fmt.Errorf("recovery codes: %w", err)
	}
	return codes, nil
}

// recoveryHash hashes a code as typed, ignoring case, spaces and dashes. The
// codes are random enough that SHA-256 needs no salt or stretching.
func recoveryHash(code string) []byte {
	c := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(code))
	sum := sha256.Sum256([]byte(c))
	return sum[:]
}
