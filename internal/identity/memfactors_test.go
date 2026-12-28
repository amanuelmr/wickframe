// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"bytes"
	"context"
	"slices"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// memFactors is the in-memory FactorRepository of memRepo, guarded by its mutex.
type memFactors struct {
	identities map[id.ID]OIDCIdentity
	passkeys   map[id.ID]Passkey
	totp       map[id.ID]TOTP
	codes      map[id.ID]map[string]bool // hash to used
}

func newMemFactors() memFactors {
	return memFactors{identities: map[id.ID]OIDCIdentity{}, passkeys: map[id.ID]Passkey{}, totp: map[id.ID]TOTP{}, codes: map[id.ID]map[string]bool{}}
}

func (m *memRepo) OIDCIdentity(_ context.Context, issuer, subject string) (OIDCIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, oi := range m.identities {
		if oi.Issuer == issuer && oi.Subject == subject {
			return oi, nil
		}
	}
	return OIDCIdentity{}, ErrNotFound
}

func (m *memRepo) OIDCIdentities(_ context.Context, user id.ID) ([]OIDCIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OIDCIdentity
	for _, oi := range m.identities {
		if oi.User == user {
			out = append(out, oi)
		}
	}
	slices.SortFunc(out, func(a, b OIDCIdentity) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

func (m *memRepo) addIdentity(oi OIDCIdentity) error {
	for _, o := range m.identities {
		if o.Issuer == oi.Issuer && o.Subject == oi.Subject {
			return ErrIdentityTaken
		}
	}
	m.identities[oi.ID] = oi
	return nil
}

func (m *memRepo) AddOIDCIdentity(_ context.Context, oi OIDCIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addIdentity(oi)
}

func (m *memRepo) CreateOIDCUser(_ context.Context, u User, oi OIDCIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.users {
		if o.Status == StatusActive && UsernameKey(o.Username) == UsernameKey(u.Username) {
			return ErrNameTaken
		}
	}
	if err := m.addIdentity(oi); err != nil {
		return err
	}
	m.users[u.ID] = u
	return nil
}

func (m *memRepo) DeleteOIDCIdentity(_ context.Context, user, oi id.ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.identities[oi]; !ok || o.User != user {
		return ErrNotFound
	}
	delete(m.identities, oi)
	return nil
}

func (m *memRepo) Passkeys(_ context.Context, user id.ID) ([]Passkey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Passkey
	for _, p := range m.passkeys {
		if p.User == user {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Passkey) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

func (m *memRepo) PasskeyByCredential(_ context.Context, credentialID []byte) (Passkey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.passkeys {
		if bytes.Equal(p.CredentialID, credentialID) {
			return p, nil
		}
	}
	return Passkey{}, ErrNotFound
}

func (m *memRepo) AddPasskey(_ context.Context, p Passkey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.passkeys {
		if bytes.Equal(o.CredentialID, p.CredentialID) {
			return ErrPasskeyTaken
		}
	}
	m.passkeys[p.ID] = p
	return nil
}

func (m *memRepo) UsePasskey(_ context.Context, p Passkey, previous uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.passkeys[p.ID]; !ok || o.SignCount != previous {
		return ErrNotFound
	}
	m.passkeys[p.ID] = p
	return nil
}

func (m *memRepo) RenamePasskey(_ context.Context, user, passkey id.ID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.passkeys[passkey]
	if !ok || p.User != user {
		return ErrNotFound
	}
	p.Name = name
	m.passkeys[passkey] = p
	return nil
}

func (m *memRepo) DeletePasskey(_ context.Context, user, passkey id.ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.passkeys[passkey]; !ok || p.User != user {
		return ErrNotFound
	}
	delete(m.passkeys, passkey)
	return nil
}

func (m *memRepo) TOTP(_ context.Context, user id.ID) (TOTP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.totp[user]
	if !ok {
		return TOTP{}, ErrNotFound
	}
	return t, nil
}

func (m *memRepo) SetTOTP(_ context.Context, t TOTP) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.totp[t.User] = t
	return nil
}

func (m *memRepo) UseTOTPStep(_ context.Context, user id.ID, step int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.totp[user]
	if !ok || t.LastStep >= step {
		return false, nil
	}
	t.LastStep = step
	m.totp[user] = t
	return true, nil
}

func (m *memRepo) DeleteTOTP(_ context.Context, user id.ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.totp, user)
	delete(m.codes, user)
	return nil
}

func (m *memRepo) SetRecoveryCodes(_ context.Context, user id.ID, hashes [][]byte, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[user] = map[string]bool{}
	for _, h := range hashes {
		m.codes[user][string(h)] = false
	}
	return nil
}

func (m *memRepo) UseRecoveryCode(_ context.Context, user id.ID, hash []byte, _ int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	used, ok := m.codes[user][string(hash)]
	if !ok || used {
		return false, nil
	}
	m.codes[user][string(hash)] = true
	return true, nil
}

func (m *memRepo) RecoveryCodesLeft(_ context.Context, user id.ID) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, used := range m.codes[user] {
		if !used {
			n++
		}
	}
	return n, nil
}
