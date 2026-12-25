// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amanuelmr/wickframe/internal/app"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
)

func newImportCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "import", Short: "Import candles into the configured database"}
	csvCmd := &cobra.Command{
		Use:   "csv <file>",
		Short: "Import a CSV or ZIP of candles into an instrument's timeframe",
		Long: "Imports the bars of a Wickframe CSV, a Binance bulk kline file or a Kraken OHLCVT file, plain or zipped, " +
			"into an instrument's timeframe (docs/guide/importing.md). Imported bars are never replaced by a source's. " +
			"A file with bad rows imports nothing unless --skip-bad is given.",
		Args: cobra.ExactArgs(1),
	}
	file := configFlags(csvCmd)
	instrument := csvCmd.Flags().String("instrument", "", "the instrument key, such as kraken:XBTUSD; one of csv: is made if missing")
	tf := csvCmd.Flags().String("tf", "", "the timeframe of the file's bars, such as 1m or 1D")
	layout := csvCmd.Flags().String("layout", string(csvimport.Wickframe), "the file's layout: wickframe, binance or kraken")
	skipBad := csvCmd.Flags().Bool("skip-bad", false, "import the good rows of a file with bad ones")
	check := csvCmd.Flags().Bool("check", false, "only report what the file holds")
	_ = csvCmd.MarkFlagRequired("instrument")
	_ = csvCmd.MarkFlagRequired("tf")
	csvCmd.RunE = func(cmd *cobra.Command, args []string) error {
		timeframe, ok := marketdata.ParseTimeframe(*tf)
		if !ok {
			return fmt.Errorf("unknown timeframe %q", *tf)
		}
		c, _, err := loadConfig(cmd, *file)
		if err != nil {
			return err
		}
		f, err := os.Open(args[0])
		if err != nil {
			return err //nolint:wrapcheck // names the file
		}
		defer func() { _ = f.Close() }()
		st, err := f.Stat()
		if err != nil {
			return err //nolint:wrapcheck // names the file
		}
		im, closeStore, err := app.Importer(cmd.Context(), c)
		if err != nil {
			return err //nolint:wrapcheck // app errors carry their own context
		}
		req := marketdata.ImportRequest{Instrument: *instrument, TF: timeframe, Layout: csvimport.Layout(*layout), SkipBad: *skipBad}
		var rep marketdata.ImportReport
		if *check {
			rep, err = im.Check(cmd.Context(), f, st.Size(), req)
		} else {
			rep, err = im.Import(cmd.Context(), f, st.Size(), req, func(written, of int) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "\rwrote %d of %d bars", written, of)
			})
			if rep.Imported > 0 {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr())
			}
		}
		if rep.Rows+rep.BadRows > 0 {
			printReport(cmd.OutOrStdout(), rep, timeframe)
		}
		return errors.Join(err, closeStore())
	}
	cmd.AddCommand(csvCmd)
	return cmd
}

func printReport(w io.Writer, rep marketdata.ImportReport, tf marketdata.Timeframe) {
	if rep.Rows > 0 {
		_, _ = fmt.Fprintf(w, "%d good %s bars, %s to %s\n", rep.Rows, tf, time.UnixMilli(rep.From).UTC().Format(time.RFC3339), time.UnixMilli(rep.To).UTC().Format(time.RFC3339))
	}
	if rep.BadRows > 0 {
		var b strings.Builder
		for _, r := range rep.Bad {
			fmt.Fprintf(&b, "  line %d: %s\n", r.Line, r.Reason)
		}
		more := ""
		if rep.BadRows > len(rep.Bad) {
			more = fmt.Sprintf(", the first %d:", len(rep.Bad))
		}
		_, _ = fmt.Fprintf(w, "%d bad rows%s\n%s", rep.BadRows, more, b.String())
	}
	_, _ = fmt.Fprintf(w, "imported %d bars\n", rep.Imported)
}
