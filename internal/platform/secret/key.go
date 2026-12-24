// SPDX-License-Identifier: AGPL-3.0-only

package secret

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// Mode is how Wickframe is deployed, which decides whether a missing master
// key may be generated.
type Mode int

// Modes.
const (
	Personal Mode = iota
	Server
)

// ErrNoKey is returned in server mode when no master key is given.
var ErrNoKey = errors.New("no secret key: set WICKFRAME_SECRET_KEY or WICKFRAME_SECRET_KEY_FILE")

// LoadKey returns the master key (11-security §5): value, base64, or else the
// base64 content of file; with neither, in personal mode, the key in
// generated, a file it writes with a new key on first run, reporting created.
func LoadKey(mode Mode, value, file, generated string) (key []byte, created bool, err error) {
	switch {
	case value != "":
		key, err = decodeKey(value)
		return key, false, err
	case file != "":
		key, err = readKey(file)
		return key, false, err
	case mode == Server:
		return nil, false, ErrNoKey
	}
	key, err = readKey(generated)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, false, err
	}
	key = GenerateKey()
	f, err := os.OpenFile(generated, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the data directory's key file
	if err != nil {
		return nil, false, fmt.Errorf("create secret key: %w", err)
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, false, fmt.Errorf("write secret key: %w", err)
	}
	return key, true, nil
}

func readKey(file string) ([]byte, error) {
	b, err := os.ReadFile(file) //nolint:gosec // the configured key file
	if err != nil {
		return nil, fmt.Errorf("read secret key: %w", err)
	}
	return decodeKey(string(b))
}

func decodeKey(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(key) != KeySize {
		return nil, fmt.Errorf("secret key: want %d bytes in base64", KeySize)
	}
	return key, nil
}
