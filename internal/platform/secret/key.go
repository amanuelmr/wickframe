// SPDX-License-Identifier: AGPL-3.0-only

package secret

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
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
var ErrNoKey = errors.New("no secret key: set security.secretKey or security.secretKeyFile (WICKFRAME_SECURITY_SECRET_KEY or WICKFRAME_SECURITY_SECRET_KEY_FILE)")

// LoadKey returns the master key (11-security §5) from value or file, both
// base64. With neither, in personal mode, it reads the key from the file
// generated, creating that file with a new key first if it does not exist,
// and reports whether it did.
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

// Exposed reports whether users other than its owner can read file. It is
// false on Windows, where file modes do not show it.
func Exposed(file string) bool {
	fi, err := os.Stat(file)
	return err == nil && runtime.GOOS != "windows" && fi.Mode().Perm()&0o044 != 0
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
