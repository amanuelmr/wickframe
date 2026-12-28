// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestFactors runs the identity.FactorRepository contract. newRepo must
// return an empty, migrated store each time it is called.
func TestFactors(t *testing.T, newRepo func(t *testing.T) identity.Repository) {
	newUsers := func(t *testing.T, repo identity.Repository) (ann, bob identity.User) {
		t.Helper()
		ann = identity.User{ID: id.New(time.UnixMilli(T0)), Username: "ann", Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
		bob = identity.User{ID: id.New(time.UnixMilli(T0)), Username: "bob", Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
		for _, u := range []identity.User{ann, bob} {
			if err := repo.CreateUser(t.Context(), u, "h"); err != nil {
				t.Fatal(err)
			}
		}
		return ann, bob
	}

	t.Run("an issuer's subject is linked to one user", func(t *testing.T) {
		repo := newRepo(t)
		ctx := t.Context()
		ann, bob := newUsers(t, repo)
		oi := identity.OIDCIdentity{ID: id.New(time.UnixMilli(T0)), User: ann.ID, Issuer: "idp.test", Subject: "s1", Email: "ann@example.com", CreatedAt: T0}
		if err := repo.AddOIDCIdentity(ctx, oi); err != nil {
			t.Fatal(err)
		}
		taken := oi
		taken.ID, taken.User = id.New(time.UnixMilli(T0+1)), bob.ID
		if err := repo.AddOIDCIdentity(ctx, taken); !errors.Is(err, identity.ErrIdentityTaken) {
			t.Errorf("linking it to bob = %v, want ErrIdentityTaken", err)
		}
		got, err := repo.OIDCIdentity(ctx, oi.Issuer, oi.Subject)
		if diff := cmp.Diff(oi, got); err != nil || diff != "" {
			t.Errorf("OIDCIdentity = %v, diff (-want +got):\n%s", err, diff)
		}
		if _, err := repo.OIDCIdentity(ctx, "other.test", oi.Subject); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("the subject at another issuer = %v, want ErrNotFound", err)
		}
		if list, err := repo.OIDCIdentities(ctx, ann.ID); err != nil || len(list) != 1 {
			t.Errorf("OIDCIdentities = %+v, %v", list, err)
		}
		if err := repo.DeleteOIDCIdentity(ctx, bob.ID, oi.ID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("bob unlinking ann's identity = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteOIDCIdentity(ctx, ann.ID, oi.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.OIDCIdentity(ctx, oi.Issuer, oi.Subject); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("an unlinked identity = %v, want ErrNotFound", err)
		}
	})

	t.Run("a user made by OpenID Connect has no password and is made with their identity", func(t *testing.T) {
		repo := newRepo(t)
		ctx := t.Context()
		newUsers(t, repo)
		u := identity.User{ID: id.New(time.UnixMilli(T0)), Username: "Ann", Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
		oi := identity.OIDCIdentity{ID: id.New(time.UnixMilli(T0)), User: u.ID, Issuer: "idp.test", Subject: "s1"}
		if err := repo.CreateOIDCUser(ctx, u, oi); !errors.Is(err, identity.ErrNameTaken) {
			t.Errorf("a user named like ann = %v, want ErrNameTaken", err)
		}
		if _, err := repo.OIDCIdentity(ctx, oi.Issuer, oi.Subject); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("the identity of the user not made = %v, want ErrNotFound", err)
		}
		u.Username = "carol"
		if err := repo.CreateOIDCUser(ctx, u, oi); err != nil {
			t.Fatal(err)
		}
		if got, err := repo.User(ctx, u.ID); err != nil || got.Username != "carol" {
			t.Errorf("User = %+v, %v", got, err)
		}
		if _, _, err := repo.UserByName(ctx, "carol"); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("signing in by password as carol = %v, want ErrNotFound", err)
		}
		dup := u
		dup.ID, dup.Username = id.New(time.UnixMilli(T0+1)), "dave"
		oi.ID, oi.User = id.New(time.UnixMilli(T0+1)), dup.ID
		if err := repo.CreateOIDCUser(ctx, dup, oi); !errors.Is(err, identity.ErrIdentityTaken) {
			t.Errorf("a second user of the identity = %v, want ErrIdentityTaken", err)
		}
		if _, err := repo.User(ctx, dup.ID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("the second user = %v, want ErrNotFound", err)
		}
	})

	t.Run("passkeys are unique, owned and counted", func(t *testing.T) {
		repo := newRepo(t)
		ctx := t.Context()
		ann, bob := newUsers(t, repo)
		p := identity.Passkey{ID: id.New(time.UnixMilli(T0)), User: ann.ID, CredentialID: []byte{1, 2, 3}, Credential: []byte(`{"a":1}`), SignCount: 7, Name: "laptop", CreatedAt: T0}
		if err := repo.AddPasskey(ctx, p); err != nil {
			t.Fatal(err)
		}
		other := p
		other.ID, other.User = id.New(time.UnixMilli(T0+1)), bob.ID
		if err := repo.AddPasskey(ctx, other); !errors.Is(err, identity.ErrPasskeyTaken) {
			t.Errorf("bob registering ann's credential = %v, want ErrPasskeyTaken", err)
		}
		got, err := repo.PasskeyByCredential(ctx, p.CredentialID)
		if diff := cmp.Diff(p, got); err != nil || diff != "" {
			t.Errorf("PasskeyByCredential = %v, diff (-want +got):\n%s", err, diff)
		}
		used := p
		used.SignCount, used.Credential, used.LastUsedAt = 8, []byte(`{"a":2}`), T0+5
		if err := repo.UsePasskey(ctx, used, 6); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("UsePasskey from a stale count = %v, want ErrNotFound", err)
		}
		if err := repo.UsePasskey(ctx, used, 7); err != nil {
			t.Fatal(err)
		}
		if list, err := repo.Passkeys(ctx, ann.ID); err != nil || len(list) != 1 || !cmp.Equal(list[0], used) {
			t.Errorf("Passkeys = %+v, %v, want %+v", list, err, used)
		}
		if err := repo.RenamePasskey(ctx, bob.ID, p.ID, "mine"); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("bob renaming ann's passkey = %v, want ErrNotFound", err)
		}
		if err := repo.RenamePasskey(ctx, ann.ID, p.ID, "work"); err != nil {
			t.Fatal(err)
		}
		if err := repo.DeletePasskey(ctx, bob.ID, p.ID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("bob removing ann's passkey = %v, want ErrNotFound", err)
		}
		if err := repo.DeletePasskey(ctx, ann.ID, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.PasskeyByCredential(ctx, p.CredentialID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("a removed passkey = %v, want ErrNotFound", err)
		}
	})

	t.Run("a TOTP step and a recovery code are used once", func(t *testing.T) {
		repo := newRepo(t)
		ctx := t.Context()
		ann, bob := newUsers(t, repo)
		if _, err := repo.TOTP(ctx, ann.ID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("TOTP before set up = %v, want ErrNotFound", err)
		}
		tt := identity.TOTP{User: ann.ID, Secret: "sealed", Enabled: true, LastStep: 10, UpdatedAt: T0}
		if err := repo.SetTOTP(ctx, tt); err != nil {
			t.Fatal(err)
		}
		for step, want := range map[int64]bool{10: false, 9: false, 11: true} {
			if ok, err := repo.UseTOTPStep(ctx, ann.ID, step); err != nil || ok != want {
				t.Errorf("UseTOTPStep(%d) = %v, %v, want %v", step, ok, err, want)
			}
			if !want {
				continue
			}
			if ok, _ := repo.UseTOTPStep(ctx, ann.ID, step); ok {
				t.Errorf("UseTOTPStep(%d) twice = true", step)
			}
		}
		if got, err := repo.TOTP(ctx, ann.ID); err != nil || got.LastStep != 11 || !got.Enabled || got.Secret != "sealed" {
			t.Errorf("TOTP = %+v, %v", got, err)
		}
		hash := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
		if err := repo.SetRecoveryCodes(ctx, ann.ID, [][]byte{hash(1), hash(2)}, T0); err != nil {
			t.Fatal(err)
		}
		if err := repo.SetRecoveryCodes(ctx, bob.ID, [][]byte{hash(3)}, T0); err != nil {
			t.Fatal(err)
		}
		if ok, err := repo.UseRecoveryCode(ctx, ann.ID, hash(3), T0); err != nil || ok {
			t.Errorf("ann using bob's code = %v, %v, want false", ok, err)
		}
		if ok, err := repo.UseRecoveryCode(ctx, ann.ID, hash(1), T0); err != nil || !ok {
			t.Errorf("UseRecoveryCode = %v, %v, want true", ok, err)
		}
		if ok, _ := repo.UseRecoveryCode(ctx, ann.ID, hash(1), T0); ok {
			t.Error("a recovery code was used twice")
		}
		if n, err := repo.RecoveryCodesLeft(ctx, ann.ID); err != nil || n != 1 {
			t.Errorf("RecoveryCodesLeft = %d, %v, want 1", n, err)
		}
		if err := repo.SetRecoveryCodes(ctx, ann.ID, [][]byte{hash(1), hash(4)}, T0); err != nil {
			t.Fatal(err)
		}
		if n, _ := repo.RecoveryCodesLeft(ctx, ann.ID); n != 2 {
			t.Errorf("codes after replacing = %d, want 2", n)
		}
		if err := repo.DeleteTOTP(ctx, ann.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.TOTP(ctx, ann.ID); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("TOTP after deleting = %v, want ErrNotFound", err)
		}
		if n, _ := repo.RecoveryCodesLeft(ctx, ann.ID); n != 0 {
			t.Errorf("codes after deleting TOTP = %d, want 0", n)
		}
		if n, _ := repo.RecoveryCodesLeft(ctx, bob.ID); n != 1 {
			t.Errorf("bob's codes = %d, want 1", n)
		}
	})
}
