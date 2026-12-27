// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// ImportSource is the slug of the instruments an import makes, which no
// configured source can take.
const ImportSource = "csv"

const (
	importBatch    = 1000 // bars written per transaction, so a large file never holds the writer long
	maxBadRows     = 100  // bad rows a report lists; it counts them all
	previewRows    = 10
	maxTickDecimal = 12
)

// ImportRequest is a file to import into an instrument's timeframe.
type ImportRequest struct {
	Instrument string // a key; one of ImportSource is made if missing
	TF         Timeframe
	Layout     csvimport.Layout
	// SkipBad imports the good rows of a file with bad ones; otherwise such a
	// file imports nothing.
	SkipBad bool
}

// BadRow is a line of a file that holds no bar to import, and why.
type BadRow struct {
	Line   int
	Reason string
}

// ImportReport is what a file holds and what of it was imported.
type ImportReport struct {
	Rows     int      // the good bars
	BadRows  int      // the lines with no good bar
	Bad      []BadRow // the first maxBadRows of them
	First    []Candle // the first good bars, for a preview
	From, To int64    // the open times of the first and last good bar
	Imported int      // bars written
}

// ErrBadFile is a file that cannot be read at all, or that has bad rows when
// they are not skipped; the report says which.
var ErrBadFile = errors.New("the file cannot be imported")

// Importer imports candles from users' files (04-market-data §6.1).
type Importer struct {
	instruments InstrumentRepository
	candles     CandleRepository
	clk         clock.Clock
}

// NewImporter returns an Importer.
func NewImporter(instruments InstrumentRepository, candles CandleRepository, clk clock.Clock) *Importer {
	return &Importer{instruments: instruments, candles: candles, clk: clk}
}

// Check reads a file of size bytes and reports what it holds, importing
// nothing.
func (im *Importer) Check(ctx context.Context, f io.ReaderAt, size int64, req ImportRequest) (ImportReport, error) {
	in, err := im.target(ctx, req, false)
	if err != nil {
		return ImportReport{}, err
	}
	rep, _, err := im.scan(ctx, f, size, req, in.Session, nil)
	return rep, err
}

// Import checks a file, then stores its good bars as imported unless it has
// bad ones that are not skipped, calling progress with the bars written so
// far. Bars missing from the file stay missing: nothing fills them.
func (im *Importer) Import(ctx context.Context, f io.ReaderAt, size int64, req ImportRequest, progress func(written, of int)) (ImportReport, error) {
	in, err := im.target(ctx, req, false)
	if err != nil {
		return ImportReport{}, err
	}
	rep, tick, err := im.scan(ctx, f, size, req, in.Session, nil)
	if err != nil {
		return rep, err
	}
	if rep.BadRows > 0 && !req.SkipBad {
		return rep, fmt.Errorf("%w: %d bad rows", ErrBadFile, rep.BadRows)
	}
	in, err = im.target(ctx, req, true)
	if err != nil {
		return rep, err
	}
	if in.Source == ImportSource && tick > 0 && (in.TickSize == 0 || tick < in.TickSize) {
		in.TickSize = tick
		if err := im.instruments.UpsertInstruments(ctx, []Instrument{in}); err != nil {
			return rep, fmt.Errorf("import into %s: %w", in.Key(), err)
		}
	}
	batch := make([]Candle, 0, importBatch)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := im.candles.UpsertCandles(ctx, batch); err != nil {
			return fmt.Errorf("import into %s: %w", in.Key(), err)
		}
		rep.Imported += len(batch)
		batch = batch[:0]
		if progress != nil {
			progress(rep.Imported, rep.Rows)
		}
		return nil
	}
	if _, _, err := im.scan(ctx, f, size, req, in.Session, func(c Candle) error {
		c.InstrumentID, c.Imported = in.ID, true
		if batch = append(batch, c); len(batch) == importBatch {
			return flush()
		}
		return nil
	}); err != nil {
		return rep, err
	}
	return rep, flush()
}

// target returns the instrument a request imports into, making one of
// ImportSource that is missing when create is set.
func (im *Importer) target(ctx context.Context, req ImportRequest, create bool) (Instrument, error) {
	source, symbol, ok := ParseInstrumentKey(req.Instrument)
	if !ok {
		return Instrument{}, fmt.Errorf("%w: %q is not an instrument key such as csv:EURUSD", ErrBadFile, req.Instrument)
	}
	in, err := im.instruments.Instrument(ctx, source, symbol)
	switch {
	case err == nil:
		return in, nil
	case !errors.Is(err, ErrNotFound):
		return Instrument{}, fmt.Errorf("import into %s: %w", req.Instrument, err)
	case source != ImportSource:
		return Instrument{}, fmt.Errorf("%w: no instrument %s; import into %s:%s to make one", ErrBadFile, req.Instrument, ImportSource, symbol)
	case !create:
		return Instrument{}, nil
	}
	in = Instrument{Source: ImportSource, Symbol: symbol, Display: symbol, Session: "24x7", Timezone: "UTC", Status: StatusActive}
	if err := im.instruments.UpsertInstruments(ctx, []Instrument{in}); err != nil {
		return Instrument{}, fmt.Errorf("import into %s: %w", in.Key(), err)
	}
	if in, err = im.instruments.Instrument(ctx, source, symbol); err != nil {
		return Instrument{}, fmt.Errorf("import into %s: %w", req.Instrument, err)
	}
	return in, nil
}

// scan reads every row of a file, checks it and passes each good bar to each,
// in order. It returns the file's report and the finest price step its bars
// use.
func (im *Importer) scan(ctx context.Context, f io.ReaderAt, size int64, req ImportRequest, sessionName string, each func(Candle) error) (ImportReport, float64, error) {
	var rep ImportReport
	r, err := csvimport.Open(f, size, req.Layout)
	if err != nil {
		return rep, 0, fmt.Errorf("%w: %w", ErrBadFile, err)
	}
	bad := func(line int, reason string) {
		rep.BadRows++
		if len(rep.Bad) < maxBadRows {
			rep.Bad = append(rep.Bad, BadRow{Line: line, Reason: reason})
		}
	}
	now := im.clk.Now().UnixMilli()
	prevT, prevLine, decimals := int64(math.MinInt64), 0, 0
	for n := 0; ; n++ {
		if n%importBatch == 0 && ctx.Err() != nil {
			return rep, 0, fmt.Errorf("import: %w", ctx.Err())
		}
		row, err := r.Next()
		var rowErr *csvimport.RowError
		switch {
		case errors.Is(err, io.EOF):
			tick := 0.0
			if rep.Rows > 0 {
				tick = math.Pow10(-decimals)
			}
			return rep, tick, nil
		case errors.As(err, &rowErr):
			bad(rowErr.Line, rowErr.Err.Error())
			continue
		case err != nil:
			return rep, 0, fmt.Errorf("%w: %w", ErrBadFile, err)
		}
		c := Candle{TF: req.TF, T: row.T, O: row.O, H: row.H, L: row.L, C: row.C, V: row.V, QV: row.QV, N: row.N}
		switch {
		case row.T == prevT:
			bad(row.Line, fmt.Sprintf("a second bar at %s, after line %d", time.UnixMilli(row.T).UTC().Format(time.RFC3339), prevLine))
			continue
		case row.T < prevT:
			bad(row.Line, fmt.Sprintf("%s is before line %d's bar; bars must be oldest first", time.UnixMilli(row.T).UTC().Format(time.RFC3339), prevLine))
			continue
		case barOpen(time.UnixMilli(row.T), req.TF, sessionName).UnixMilli() != row.T:
			bad(row.Line, fmt.Sprintf("%s is not the open of a %s bar", time.UnixMilli(row.T).UTC().Format(time.RFC3339), req.TF))
			continue
		case barsBefore(time.UnixMilli(row.T).UTC(), req.TF, -1).UnixMilli() > now:
			bad(row.Line, "the bar has not closed yet")
			continue
		}
		if err := ValidateCandle(CandleUpdate{Sub: StreamSub{TF: req.TF}, T: c.T, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V}); err != nil {
			bad(row.Line, err.Error())
			continue
		}
		prevT, prevLine = row.T, row.Line
		rep.Rows++
		if rep.Rows == 1 {
			rep.From = row.T
		}
		rep.To = row.T
		if len(rep.First) < previewRows {
			rep.First = append(rep.First, c)
		}
		for _, x := range []float64{row.O, row.H, row.L, row.C} {
			decimals = max(decimals, decimalPlaces(x))
		}
		if each != nil {
			if err := each(c); err != nil {
				return rep, 0, err
			}
		}
	}
}

// decimalPlaces returns the digits after the point of x's shortest form, at
// most maxTickDecimal.
func decimalPlaces(x float64) int {
	s := strconv.FormatFloat(x, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return min(len(s)-i-1, maxTickDecimal)
	}
	return 0
}
