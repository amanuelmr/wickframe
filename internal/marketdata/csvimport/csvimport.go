// SPDX-License-Identifier: AGPL-3.0-only

// Package csvimport reads candles from the files users import: the Wickframe
// CSV, Binance's bulk kline files and Kraken's OHLCVT files, plain or in a ZIP
// (docs/guide/importing.md). It translates the format only; checking the bars
// is the importer's job.
package csvimport

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
)

// Layout is the format of a file.
type Layout string

// The layouts a file can have.
const (
	Wickframe Layout = "wickframe"
	Binance   Layout = "binance"
	Kraken    Layout = "kraken"
)

// Layouts are the layouts a file can have.
var Layouts = []Layout{Wickframe, Binance, Kraken}

// Row is one bar of a file.
type Row struct {
	Line       int   // the line it is on, from 1
	T          int64 // open time, Unix ms UTC
	O, H, L, C float64
	V          float64
	QV         *float64
	N          *int32
}

// RowError is a line that holds no bar.
type RowError struct {
	Line int
	Err  error
}

func (e *RowError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }
func (e *RowError) Unwrap() error { return e.Err }

// Reader reads the rows of a file in order.
type Reader struct {
	csv    *csv.Reader
	layout Layout
	cols   map[string]int // the Wickframe CSV's columns by name
	first  bool
}

// wickframeColumns are the Wickframe CSV's columns, the first six required.
var wickframeColumns = []string{"time", "open", "high", "low", "close", "volume", "quote_volume", "trades"}

// zipMagic starts a ZIP file.
var zipMagic = []byte("PK\x03\x04")

// Open returns a Reader of a file of size bytes: a CSV, or a ZIP holding one.
func Open(f io.ReaderAt, size int64, layout Layout) (*Reader, error) {
	if !slices.Contains(Layouts, layout) {
		return nil, fmt.Errorf("unknown layout %q", layout)
	}
	head := make([]byte, len(zipMagic))
	if _, err := f.ReadAt(head, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read the file: %w", err)
	}
	var r io.Reader = io.NewSectionReader(f, 0, size)
	if bytes.Equal(head, zipMagic) {
		z, err := zip.NewReader(f, size)
		if err != nil {
			return nil, fmt.Errorf("read the ZIP: %w", err)
		}
		var files []*zip.File
		for _, e := range z.File {
			if !e.FileInfo().IsDir() {
				files = append(files, e)
			}
		}
		if len(files) != 1 {
			return nil, fmt.Errorf("the ZIP holds %d files; it must hold one CSV", len(files))
		}
		if r, err = files[0].Open(); err != nil {
			return nil, fmt.Errorf("read the ZIP: %w", err)
		}
	}
	c := csv.NewReader(r)
	c.FieldsPerRecord = -1
	c.ReuseRecord = true
	return &Reader{csv: c, layout: layout, first: true}, nil
}

// Next returns the next row, a *RowError for a line that holds none, after
// which reading goes on, or io.EOF at the end. A Wickframe CSV whose header is
// not valid is an error that ends reading.
func (r *Reader) Next() (Row, error) {
	for {
		rec, err := r.csv.Read()
		var perr *csv.ParseError
		if errors.As(err, &perr) {
			return Row{}, &RowError{Line: perr.Line, Err: perr.Err}
		}
		if err != nil {
			return Row{}, err //nolint:wrapcheck // io.EOF, or the file's read error
		}
		line, _ := r.csv.FieldPos(0)
		first := r.first
		r.first = false
		if first && len(rec) > 0 {
			rec[0] = strings.TrimPrefix(rec[0], "\uFEFF")
		}
		switch {
		case r.layout == Wickframe && first:
			if err := r.header(rec); err != nil {
				return Row{}, err
			}
			continue
		case r.layout == Binance && first && rec[0] == "open_time":
			continue
		}
		row, err := r.parse(rec)
		if err != nil {
			return Row{}, &RowError{Line: line, Err: err}
		}
		row.Line = line
		return row, nil
	}
}

func (r *Reader) header(rec []string) error {
	r.cols = map[string]int{}
	for i, name := range rec {
		if !slices.Contains(wickframeColumns, name) {
			return fmt.Errorf("line 1: unknown column %q; the columns are %s", name, strings.Join(wickframeColumns, ", "))
		}
		if _, ok := r.cols[name]; ok {
			return fmt.Errorf("line 1: column %q twice", name)
		}
		r.cols[name] = i
	}
	for _, name := range wickframeColumns[:6] {
		if _, ok := r.cols[name]; !ok {
			return fmt.Errorf("line 1: no %q column", name)
		}
	}
	return nil
}

func (r *Reader) parse(rec []string) (Row, error) {
	var row Row
	var err error
	switch r.layout {
	case Wickframe:
		if len(rec) != len(r.cols) {
			return Row{}, fmt.Errorf("%d fields, want %d", len(rec), len(r.cols))
		}
		f := func(name string) string { return rec[r.cols[name]] }
		if row.T, err = wickframeTime(f("time")); err != nil {
			return Row{}, err
		}
		if err = prices(&row, f("open"), f("high"), f("low"), f("close"), f("volume")); err != nil {
			return Row{}, err
		}
		if i, ok := r.cols["quote_volume"]; ok && rec[i] != "" {
			if row.QV, err = decimal("quote_volume", rec[i]); err != nil {
				return Row{}, err
			}
		}
		if i, ok := r.cols["trades"]; ok && rec[i] != "" {
			if row.N, err = count(rec[i]); err != nil {
				return Row{}, err
			}
		}
	case Binance:
		if len(rec) != 12 {
			return Row{}, fmt.Errorf("%d fields, want 12", len(rec))
		}
		t, err := integer("open_time", rec[0])
		if err != nil {
			return Row{}, err
		}
		// Spot files from 2025 on are in microseconds.
		if row.T = t; t >= 1e15 {
			row.T = t / 1000
		}
		if err = prices(&row, rec[1], rec[2], rec[3], rec[4], rec[5]); err != nil {
			return Row{}, err
		}
		if row.QV, err = decimal("quote_volume", rec[7]); err != nil {
			return Row{}, err
		}
		if row.N, err = count(rec[8]); err != nil {
			return Row{}, err
		}
	case Kraken:
		if len(rec) != 7 {
			return Row{}, fmt.Errorf("%d fields, want 7", len(rec))
		}
		t, err := integer("timestamp", rec[0])
		if err != nil {
			return Row{}, err
		}
		row.T = t * 1000
		if err = prices(&row, rec[1], rec[2], rec[3], rec[4], rec[5]); err != nil {
			return Row{}, err
		}
		if row.N, err = count(rec[6]); err != nil {
			return Row{}, err
		}
	}
	return row, nil
}

// wickframeTime reads an RFC 3339 time or Unix milliseconds.
func wickframeTime(s string) (int64, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli(), nil
	}
	ms, err := integer("time", s)
	if err != nil {
		return 0, errors.New("time: not an RFC 3339 time or Unix milliseconds")
	}
	return ms, nil
}

func prices(row *Row, o, h, l, c, v string) error {
	for _, f := range []struct {
		name string
		s    string
		to   *float64
	}{{"open", o, &row.O}, {"high", h, &row.H}, {"low", l, &row.L}, {"close", c, &row.C}, {"volume", v, &row.V}} {
		x, err := feed.ParseDecimal(f.s)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		*f.to = x
	}
	return nil
}

func decimal(name, s string) (*float64, error) {
	x, err := feed.ParseDecimal(s)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &x, nil
}

func integer(name, s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: %q is not a whole number of time units", name, s)
	}
	return n, nil
}

func count(s string) (*int32, error) {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 0 {
		return nil, fmt.Errorf("trades: %q is not a count", s)
	}
	n32 := int32(n)
	return &n32, nil
}
