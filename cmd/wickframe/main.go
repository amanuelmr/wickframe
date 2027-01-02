// SPDX-License-Identifier: AGPL-3.0-only

// Command wickframe is the Wickframe server and CLI.
package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/amanuelmr/wickframe/internal/script/worker"

	"github.com/amanuelmr/wickframe/internal/app"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := newRootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "wickframe",
		Short:        "Self-hosted charting and alerting for market data",
		SilenceUsage: true,
	}
	root.AddCommand(
		&cobra.Command{
			Use:   "version",
			Short: "Print the version",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "wickframe", version, app.Commit(), runtime.Version())
				return err
			},
		},
		newServeCmd(),
		newConfigCmd(),
		newHealthcheckCmd(),
		newUserCmd(),
		newImportCmd(),
		newBackupCmd(),
		newRestoreCmd(),
		&cobra.Command{
			Use:    worker.Command + " <memory-mib>",
			Short:  "Run users' scripts for the server; the server starts it",
			Hidden: true,
			Args:   cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				mib, err := strconv.Atoi(args[0])
				if err != nil || mib <= 0 {
					return fmt.Errorf("want the memory in MiB, not %q", args[0])
				}
				worker.Main(mib)
				return nil
			},
		},
		&cobra.Command{
			Use:   "openapi",
			Short: "Print the HTTP API's OpenAPI document as YAML",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				doc, err := app.OpenAPI()
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(doc)
				return err
			},
		},
	)
	return root
}

func newServeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the Wickframe server",
		Args:  cobra.NoArgs,
	}
	file := configFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, o, err := loadConfig(cmd, *file)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		var level slog.Level
		_ = level.UnmarshalText([]byte(c.Log.Level))
		log, err := logx.New(cmd.ErrOrStderr(), logx.Format(c.Log.Format), level)
		if err != nil {
			return err //nolint:wrapcheck // already says what failed
		}
		ln, err := new(net.ListenConfig).Listen(ctx, "tcp", c.Server.Listen)
		if err != nil {
			return fmt.Errorf("listen on server.listen %s: %w", c.Server.Listen, err)
		}
		if err := app.Run(ctx, ln, app.Options{Config: c, SourcesGiven: o.From("sources") != "default", Version: version}, log); err != nil {
			return err //nolint:wrapcheck // app errors carry their own context
		}
		log.Info("stopped")
		return nil
	}
	return cmd
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Check or show the configuration"}
	validate := &cobra.Command{
		Use:   "validate",
		Short: "Check the configuration serve would use",
		Args:  cobra.NoArgs,
	}
	vfile := configFlags(validate)
	validate.RunE = func(cmd *cobra.Command, _ []string) error {
		if _, _, err := loadConfig(cmd, *vfile); err != nil {
			return err
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "the configuration is valid")
		return err
	}
	printCmd := &cobra.Command{
		Use:   "print",
		Short: "Print the configuration serve would use and where each value comes from",
		Args:  cobra.NoArgs,
	}
	pfile := configFlags(printCmd)
	redacted := printCmd.Flags().Bool("redacted", true, "show only whether each secret is set, which is the only way it prints")
	printCmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if !*redacted {
			return errors.New("config print never shows secret values")
		}
		_, o, err := loadConfig(cmd, *pfile)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(cmd.OutOrStdout(), o.Print())
		return err
	}
	docs := &cobra.Command{
		Use:   "docs",
		Short: "Print the configuration reference, in Markdown",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), config.Reference())
			return err
		},
	}
	cmd.AddCommand(validate, printCmd, docs)
	return cmd
}

// configFlags adds the flags that set config keys, and --config, returning
// where the config file's name goes.
func configFlags(cmd *cobra.Command) *string {
	f := cmd.Flags()
	f.String("addr", "127.0.0.1:7317", "address to listen on, which must be loopback in personal mode (server.listen)")
	f.String("data-dir", "", "directory for the database (dataDir; default: the user's data directory)")
	f.String("public-url", "", "URL browsers use to reach the server, such as https://charts.example.com, and the only host it then answers (server.publicURL)")
	f.StringSlice("sources", []string{"binance"}, "market data sources to store on the first start, after which they are configured in the app: binance, kraken, coinbase, or fake for offline demo data (sources)")
	return f.String("config", "", "a wickframe.yaml config file (or "+config.ConfigEnv+")")
}

// loadConfig loads the configuration from the config file, the environment
// and the flags set.
func loadConfig(cmd *cobra.Command, file string) (config.Config, config.Origins, error) {
	set := map[string]any{}
	for flag, key := range config.Flags() {
		if !cmd.Flags().Changed(flag) {
			continue
		}
		if flag == "sources" {
			set[key], _ = cmd.Flags().GetStringSlice(flag)
		} else {
			set[key], _ = cmd.Flags().GetString(flag)
		}
	}
	if file == "" {
		file = os.Getenv(config.ConfigEnv)
	}
	return config.Load(file, os.Environ(), set) //nolint:wrapcheck // its errors name the key and where it came from
}
