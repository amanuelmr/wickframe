// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/amanuelmr/wickframe/internal/app"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/identity"
)

// runUser runs a user command on the database in dir, with stdin as the
// password, and returns what it printed.
func runUser(t *testing.T, dir, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(append(append([]string{"user"}, args...), "--data-dir", dir))
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func accounts(t *testing.T, dir string) *identity.Service {
	t.Helper()
	c, _, err := config.Load("", nil, map[string]any{"dataDir": dir})
	if err != nil {
		t.Fatal(err)
	}
	ids, _, closeStore, err := app.Accounts(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeStore() })
	return ids
}

func TestUserCommandsAddAdminsAndResetPasswordsOnTheHost(t *testing.T) {
	dir := t.TempDir()
	if out, err := runUser(t, dir, "first password!\n", "create", "--admin", "root"); err != nil || out != "added admin root\n" {
		t.Fatalf("create --admin root = %q, %v", out, err)
	}
	// An admin exists, as when the only one is locked out.
	if out, err := runUser(t, dir, "rescue password\n", "create", "--admin", "rescue"); err != nil || out != "added admin rescue\n" {
		t.Fatalf("create --admin rescue = %q, %v", out, err)
	}
	if _, err := runUser(t, dir, "short\n", "create", "ann"); err == nil || err.Error() != "password must be 12 to 128 characters" {
		t.Errorf("create with a short password = %v", err)
	}

	ids := accounts(t, dir)
	root, err := ids.Authenticate(t.Context(), "root", "first password!")
	if err != nil || root.ID != identity.PersonalOwner {
		t.Fatalf("root = %+v, %v; want the personal owner", root, err)
	}
	if _, err := runUser(t, dir, "second password\n", "reset-password", "root"); err != nil {
		t.Fatal(err)
	}
	if _, err := ids.Principal(t.Context(), root.ID, root.Epoch); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("root's session from before the reset = %v, want ended", err)
	}
	if _, err := ids.Authenticate(t.Context(), "root", "second password"); err != nil {
		t.Errorf("the new password = %v", err)
	}
	if _, err := runUser(t, dir, "second password\n", "reset-password", "nobody"); err == nil || err.Error() != "no such user" {
		t.Errorf("reset-password of an unknown user = %v", err)
	}
}
