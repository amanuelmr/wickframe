// SPDX-License-Identifier: AGPL-3.0-only

package secret_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

func TestLoadKeyGeneratesAnOwnerOnlyKeyOnceInPersonalMode(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "secret.key")
	key, created, err := secret.LoadKey(secret.Personal, "", "", file)
	if err != nil || !created || len(key) != secret.KeySize {
		t.Fatalf("first LoadKey = %d bytes, created %v, %v; want a new key", len(key), created, err)
	}
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v, %v; want mode 0600", info.Mode(), err)
	}
	again, created, err := secret.LoadKey(secret.Personal, "", "", file)
	if err != nil || created || !bytes.Equal(again, key) {
		t.Fatalf("second LoadKey: created %v, %v, same key %v; want the stored key", created, err, bytes.Equal(again, key))
	}
}

func TestLoadKeyPrefersTheGivenKey(t *testing.T) {
	t.Parallel()
	key := secret.GenerateKey()
	encoded := base64.StdEncoding.EncodeToString(key)
	dir := t.TempDir()
	file := filepath.Join(dir, "given.key")
	if err := os.WriteFile(file, []byte(encoded+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(dir, "secret.key")
	for name, args := range map[string][2]string{"value": {encoded, file + ".missing"}, "file": {"", file}} {
		got, created, err := secret.LoadKey(secret.Server, args[0], args[1], generated)
		if err != nil || created || !bytes.Equal(got, key) {
			t.Errorf("%s: LoadKey = created %v, %v, same key %v", name, created, err, bytes.Equal(got, key))
		}
	}
	if _, err := os.Stat(generated); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a key was generated although one was given: %v", err)
	}
	if _, _, err := secret.LoadKey(secret.Personal, "c2hvcnQ=", "", generated); err == nil {
		t.Error("LoadKey accepted a 5-byte key")
	}
}

func TestLoadKeyFailsWithoutAKeyInServerMode(t *testing.T) {
	t.Parallel()
	generated := filepath.Join(t.TempDir(), "secret.key")
	if _, _, err := secret.LoadKey(secret.Server, "", "", generated); !errors.Is(err, secret.ErrNoKey) {
		t.Fatalf("LoadKey in server mode without a key = %v, want ErrNoKey", err)
	}
	if _, err := os.Stat(generated); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("server mode generated a key: %v", err)
	}
}

func TestExposedReportsAKeyFileOthersCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not show who can read a file on Windows")
	}
	file := filepath.Join(t.TempDir(), "key")
	for _, c := range []struct {
		mode os.FileMode
		want bool
	}{{0o600, false}, {0o640, true}, {0o444, true}} {
		if err := os.WriteFile(file, nil, c.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, c.mode); err != nil {
			t.Fatal(err)
		}
		if got := secret.Exposed(file); got != c.want {
			t.Errorf("Exposed with mode %v = %v, want %v", c.mode, got, c.want)
		}
	}
}
