// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/amanuelmr/wickframe/internal/app"
)

func newBackupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backup [file]",
		Short: "Back up the database while the server runs; the secret key is not included",
		Long: "Writes a consistent backup of the database, by default to wickframe-backup-<time>.tar.gz.\n" +
			"It holds data source credentials and channel secrets encrypted, never the secret key\n" +
			"that decrypts them: back the key up separately, or they are lost on restore.",
		Args: cobra.MaximumNArgs(1),
	}
	file := configFlags(cmd)
	noMarket := cmd.Flags().Bool("without-market-data", false, "leave out candles and their coverage, which can be fetched again")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, _, err := loadConfig(cmd, *file)
		if err != nil {
			return err
		}
		out := "wickframe-backup-" + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz" //nolint:forbidigo // a file name, not app time
		if len(args) == 1 {
			out = args[0]
		}
		m, err := app.Backup(cmd.Context(), c, version, out, !*noMarket)
		if err != nil {
			return err //nolint:wrapcheck // says what failed
		}
		what := "with market data"
		if !m.MarketData {
			what = "without market data"
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "backed up the %s database at schema %d, %s, to %s\n", m.Driver, m.Schema, what, out)
		return err
	}
	return cmd
}

func newRestoreCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restore <file>",
		Short: "Replace the database with a backup, with the server stopped",
		Long: "Checks the backup, replaces the database with it and migrates it to this version.\n" +
			"The server must be stopped. Source credentials and channel secrets are readable only\n" +
			"with the secret key the backed-up server used.",
		Args: cobra.ExactArgs(1),
	}
	file := configFlags(cmd)
	force := cmd.Flags().Bool("force", false, "replace a database that has data")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, _, err := loadConfig(cmd, *file)
		if err != nil {
			return err
		}
		m, err := app.Restore(cmd.Context(), c, args[0], *force)
		if err != nil {
			return err //nolint:wrapcheck // says what failed
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "restored the backup of %s, made by Wickframe %s at schema %d; it needs the secret key that server used\n",
			m.CreatedAt.Format(time.RFC3339), m.Version, m.Schema)
		return err
	}
	return cmd
}
