// SPDX-License-Identifier: AGPL-3.0-only

// Package export writes stored candles to files users take elsewhere
// (FR-DATA-15): the Wickframe CSV, which imports back as it is
// (docs/guide/importing.md), and Parquet. It writes as it reads, page by page.
package export

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// Format is a file format.
type Format string

// The formats.
const (
	CSV     Format = "csv"
	Parquet Format = "parquet"
)

// Write writes the candles next returns, oldest first, until it returns none.
func Write(w io.Writer, f Format, next func() ([]marketdata.Candle, error)) error {
	switch f {
	case CSV:
		return writeCSV(w, next)
	case Parquet:
		return writeParquet(w, next)
	}
	return fmt.Errorf("unknown format %q", f)
}

func writeCSV(w io.Writer, next func() ([]marketdata.Candle, error)) error {
	b := bufio.NewWriter(w)
	if _, err := b.WriteString("time,open,high,low,close,volume,quote_volume,trades\n"); err != nil {
		return err //nolint:wrapcheck // the caller's writer's own error
	}
	var line []byte
	for {
		cs, err := next()
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			break
		}
		line = line[:0]
		for _, c := range cs {
			line = time.UnixMilli(c.T).UTC().AppendFormat(line, time.RFC3339Nano)
			for _, x := range []float64{c.O, c.H, c.L, c.C, c.V} {
				line = strconv.AppendFloat(append(line, ','), x, 'f', -1, 64)
			}
			line = append(line, ',')
			if c.QV != nil {
				line = strconv.AppendFloat(line, *c.QV, 'f', -1, 64)
			}
			line = append(line, ',')
			if c.N != nil {
				line = strconv.AppendInt(line, int64(*c.N), 10)
			}
			line = append(line, '\n')
		}
		if _, err := b.Write(line); err != nil {
			return err //nolint:wrapcheck // as above
		}
	}
	return b.Flush() //nolint:wrapcheck // as above
}

// Row is a candle as a Parquet row.
type Row struct {
	Time        int64    `parquet:"time,timestamp(millisecond)"`
	Open        float64  `parquet:"open"`
	High        float64  `parquet:"high"`
	Low         float64  `parquet:"low"`
	Close       float64  `parquet:"close"`
	Volume      float64  `parquet:"volume"`
	QuoteVolume *float64 `parquet:"quote_volume,optional"`
	Trades      *int32   `parquet:"trades,optional"`
}

// rowGroup is how many rows a Parquet row group holds, which the writer keeps
// in memory until it is full.
const rowGroup = 100_000

func writeParquet(w io.Writer, next func() ([]marketdata.Candle, error)) error {
	pw := parquet.NewGenericWriter[Row](w, parquet.MaxRowsPerRowGroup(rowGroup), parquet.Compression(&parquet.Zstd))
	for {
		cs, err := next()
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			break
		}
		rows := make([]Row, len(cs))
		for i, c := range cs {
			rows[i] = Row{c.T, c.O, c.H, c.L, c.C, c.V, c.QV, c.N}
		}
		if _, err := pw.Write(rows); err != nil {
			return fmt.Errorf("write parquet: %w", err)
		}
	}
	if err := pw.Close(); err != nil {
		return fmt.Errorf("write parquet: %w", err)
	}
	return nil
}
