// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var (
	_ marketdata.InstrumentRepository = (*Store)(nil)
	_ marketdata.CoverageRepository   = (*Store)(nil)
)

// UpsertInstruments implements marketdata.InstrumentRepository.
func (s *Store) UpsertInstruments(ctx context.Context, instruments []marketdata.Instrument) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("upsert instruments: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.w.WithTx(tx)
	for _, in := range instruments {
		err := q.UpsertInstrument(ctx, db.UpsertInstrumentParams{
			Source: in.Source, Symbol: in.Symbol, Display: in.Display, Kind: string(in.Kind),
			Base: in.Base, Quote: in.Quote, TickSize: in.TickSize, LotSize: in.LotSize,
			Session: in.Session, Timezone: in.Timezone, Status: string(in.Status),
		})
		if err != nil {
			return fmt.Errorf("upsert instrument %s: %w", in.Key(), err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("upsert instruments: %w", err)
	}
	return nil
}

// Instrument implements marketdata.InstrumentRepository.
func (s *Store) Instrument(ctx context.Context, source, symbol string) (marketdata.Instrument, error) {
	row, err := s.r.Instrument(ctx, db.InstrumentParams{Source: source, Symbol: symbol})
	if errors.Is(err, sql.ErrNoRows) {
		return marketdata.Instrument{}, fmt.Errorf("instrument %s:%s: %w", source, symbol, marketdata.ErrNotFound)
	}
	if err != nil {
		return marketdata.Instrument{}, fmt.Errorf("instrument %s:%s: %w", source, symbol, err)
	}
	return instrument(row), nil
}

// SourceInstruments implements marketdata.InstrumentRepository.
func (s *Store) SourceInstruments(ctx context.Context, source string) ([]marketdata.Instrument, error) {
	rows, err := s.r.SourceInstruments(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("instruments of %s: %w", source, err)
	}
	return instruments(rows), nil
}

// SearchInstruments implements marketdata.InstrumentRepository.
func (s *Store) SearchInstruments(ctx context.Context, q marketdata.InstrumentQuery) ([]marketdata.Instrument, error) {
	afterSource, afterSymbol, _ := marketdata.ParseInstrumentKey(q.After)
	afterRank := q.AfterRank
	if q.After == "" {
		afterRank = -1
	}
	rows, err := s.r.SearchInstruments(ctx, db.SearchInstrumentsParams{
		Text: q.Text, Prefix: strings.ReplaceAll(q.Text, "%", "") + "%", Source: q.Source, Kind: string(q.Kind),
		AfterRank: int64(afterRank), AfterSource: afterSource, AfterSymbol: afterSymbol, RowLimit: int64(q.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("search instruments: %w", err)
	}
	out := make([]marketdata.Instrument, len(rows))
	for i, r := range rows {
		out[i] = instrument(db.Instrument{
			ID: r.ID, Source: r.Source, Symbol: r.Symbol, Display: r.Display, Kind: r.Kind, Base: r.Base, Quote: r.Quote,
			TickSize: r.TickSize, LotSize: r.LotSize, Session: r.Session, Timezone: r.Timezone, Status: r.Status,
		})
	}
	return out, nil
}

func instrument(r db.Instrument) marketdata.Instrument {
	return marketdata.Instrument{
		ID: int32(r.ID), Source: r.Source, Symbol: r.Symbol, Display: r.Display, //nolint:gosec // IDs stay within int32
		Kind: marketdata.InstrumentKind(r.Kind), Base: r.Base, Quote: r.Quote, TickSize: r.TickSize, LotSize: r.LotSize,
		Session: r.Session, Timezone: r.Timezone, Status: marketdata.InstrumentStatus(r.Status),
	}
}

func instruments(rows []db.Instrument) []marketdata.Instrument {
	out := make([]marketdata.Instrument, len(rows))
	for i, r := range rows {
		out[i] = instrument(r)
	}
	return out
}

// Coverage implements marketdata.CoverageRepository.
func (s *Store) Coverage(ctx context.Context, sr marketdata.Series, r marketdata.Range) ([]marketdata.Range, error) {
	rows, err := s.r.Coverage(ctx, db.CoverageParams{InstrumentID: int64(sr.InstrumentID), Tf: int64(sr.TF), FromT: r.From, ToT: r.To})
	if err != nil {
		return nil, fmt.Errorf("coverage %d/%d: %w", sr.InstrumentID, sr.TF, err)
	}
	out := make([]marketdata.Range, len(rows))
	for i, row := range rows {
		out[i] = marketdata.Range{From: row.FromT, To: row.ToT}
	}
	return out, nil
}

// AddCoverage implements marketdata.CoverageRepository.
func (s *Store) AddCoverage(ctx context.Context, sr marketdata.Series, r marketdata.Range) error {
	if r.From >= r.To {
		return nil
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("add coverage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.w.WithTx(tx)
	id, tf := int64(sr.InstrumentID), int64(sr.TF)
	touching, err := q.TouchingCoverage(ctx, db.TouchingCoverageParams{InstrumentID: id, Tf: tf, FromT: r.From, ToT: r.To})
	if err != nil {
		return fmt.Errorf("add coverage: %w", err)
	}
	for _, t := range touching {
		r.From, r.To = min(r.From, t.FromT), max(r.To, t.ToT)
	}
	if err := q.DeleteTouchingCoverage(ctx, db.DeleteTouchingCoverageParams{InstrumentID: id, Tf: tf, FromT: r.From, ToT: r.To}); err != nil {
		return fmt.Errorf("add coverage: %w", err)
	}
	if err := q.InsertCoverage(ctx, db.InsertCoverageParams{InstrumentID: id, Tf: tf, FromT: r.From, ToT: r.To}); err != nil {
		return fmt.Errorf("add coverage: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("add coverage: %w", err)
	}
	return nil
}
