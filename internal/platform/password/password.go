// SPDX-License-Identifier: AGPL-3.0-only

// Package password hashes passwords with Argon2id, keeping the parameters in
// each hash so they can be raised later (ADR-0014).
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are Argon2id's cost parameters.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
}

// DefaultParams are ADR-0014's: m = 46 MiB, t = 1, p = 1, one of OWASP's
// equivalent minimum configurations.
var DefaultParams = Params{Memory: 46 * 1024, Time: 1, Threads: 1}

const (
	saltLen = 16
	keyLen  = 32
)

// Each hash holds Params.Memory for its duration, so concurrent sign-ins are
// capped to keep a burst of them from exhausting memory.
var hashing = make(chan struct{}, 4)

// ErrMalformedHash is returned for a hash this package did not make.
var ErrMalformedHash = errors.New("malformed password hash")

// Hash returns password's Argon2id hash as a PHC string, which holds the
// parameters.
func Hash(password string, p Params) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("salt: %w", err)
	}
	key := derive(password, salt, p)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.Memory, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// Check reports whether password matches hash, and whether hash was made with
// parameters other than p.
func Check(password, hash string, p Params) (ok, stale bool, err error) {
	got, salt, key, err := Parse(hash)
	if err != nil {
		return false, false, err
	}
	return subtle.ConstantTimeCompare(derive(password, salt, got), key) == 1, got != p, nil
}

func derive(password string, salt []byte, p Params) []byte {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, keyLen)
}

// Parse returns a hash's parameters, salt and key.
func Parse(hash string) (Params, []byte, []byte, error) {
	parts := strings.Split(hash, "$")
	var p Params
	var v int
	if len(parts) != 6 || parts[1] != "argon2id" {
		return p, nil, nil, ErrMalformedHash
	}
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return p, nil, nil, ErrMalformedHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, ErrMalformedHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return p, nil, nil, ErrMalformedHash
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return p, nil, nil, ErrMalformedHash
	}
	return p, salt, key, nil
}
