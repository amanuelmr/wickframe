// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/amanuelmr/wickframe/internal/app"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
)

func newUserCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage server mode's accounts on this host, such as when the admins are locked out",
	}
	create := &cobra.Command{
		Use:   "create <username>",
		Short: "Add a user, reading the password from stdin or a prompt",
		Args:  cobra.ExactArgs(1),
	}
	cfile := configFlags(create)
	admin := create.Flags().Bool("admin", false, "make the user an admin")
	create.RunE = func(cmd *cobra.Command, args []string) error {
		role := identity.RoleMember
		if *admin {
			role = identity.RoleAdmin
		}
		return withAccounts(cmd, *cfile, func(ids *identity.Service, log *audit.Service, pass string) error {
			u, err := ids.AddUser(cmd.Context(), args[0], pass, role)
			if err != nil {
				return userError(err)
			}
			if err := log.Record(cmd.Context(), hostEntry(cmd, audit.UserCreate, u, map[string]string{"username": u.Username, "role": string(u.Role)})); err != nil {
				return err //nolint:wrapcheck // says what failed
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "added %s %s\n", u.Role, u.Username)
			return err
		})
	}
	reset := &cobra.Command{
		Use:   "reset-password <username>",
		Short: "Give a user a new password, read from stdin or a prompt, and end their sessions",
		Args:  cobra.ExactArgs(1),
	}
	rfile := configFlags(reset)
	reset.RunE = func(cmd *cobra.Command, args []string) error {
		return withAccounts(cmd, *rfile, func(ids *identity.Service, log *audit.Service, pass string) error {
			u, err := ids.ResetPassword(cmd.Context(), args[0], pass)
			if err != nil {
				return userError(err)
			}
			if err := log.Record(cmd.Context(), hostEntry(cmd, audit.PasswordReset, u, nil)); err != nil {
				return err //nolint:wrapcheck // says what failed
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "reset the password of %s and ended their sessions\n", u.Username)
			return err
		})
	}
	cmd.AddCommand(create, reset)
	return cmd
}

// hostEntry is the audit entry of a command run on the host, which has no
// actor or client address.
func hostEntry(cmd *cobra.Command, action audit.Action, u identity.User, detail map[string]string) audit.Entry {
	return audit.Entry{Action: action, Target: "user:" + u.ID.String(), IP: "host", UserAgent: cmd.CommandPath(), Outcome: audit.Success, Detail: detail}
}

// withAccounts reads a password and runs f on the configured database.
func withAccounts(cmd *cobra.Command, file string, f func(*identity.Service, *audit.Service, string) error) error {
	c, _, err := loadConfig(cmd, file)
	if err != nil {
		return err
	}
	pass, err := readPassword(cmd)
	if err != nil {
		return err
	}
	ids, log, closeStore, err := app.Accounts(cmd.Context(), c)
	if err != nil {
		return err //nolint:wrapcheck // app errors carry their own context
	}
	return errors.Join(f(ids, log, pass), closeStore())
}

// readPassword prompts twice without echo on a terminal, and otherwise reads
// one line from stdin. A password is never an argument, which other users of
// the host could see.
func readPassword(cmd *cobra.Command) (string, error) {
	if in, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(in.Fd())) { //nolint:gosec // a file descriptor fits an int
		ask := func(prompt string) (string, error) {
			_, _ = fmt.Fprint(cmd.ErrOrStderr(), prompt)
			b, err := term.ReadPassword(int(in.Fd())) //nolint:gosec // a file descriptor fits an int
			_, _ = fmt.Fprintln(cmd.ErrOrStderr())
			return string(b), err //nolint:wrapcheck // a terminal error says what failed
		}
		pass, err := ask("Password: ")
		if err != nil {
			return "", err
		}
		again, err := ask("Again: ")
		if err != nil {
			return "", err
		}
		if pass != again {
			return "", errors.New("the passwords differ")
		}
		return pass, nil
	}
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// userError words an identity error for the command line.
func userError(err error) error {
	var v *identity.ValidationError
	switch {
	case errors.As(err, &v):
		return fmt.Errorf("%s %s", strings.TrimPrefix(v.Field, "body."), v.Message)
	case errors.Is(err, identity.ErrNotFound):
		return errors.New("no such user")
	}
	return err
}
