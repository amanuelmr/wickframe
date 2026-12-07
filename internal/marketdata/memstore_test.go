// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// memStore is an in-memory store for core tests, which may not import the
// store adapters. Its coverage ranges are kept merged like the adapters'.
type memStore struct {
	mu          sync.Mutex
	candles     map[marketdata.Series]map[int64]marketdata.Candle
	coverage    map[marketdata.Series][]marketdata.Range
	instruments []marketdata.Instrument
	gaps        []marketdata.Gap
}

func newMemStore() *memStore {
	return &memStore{
		candles:  map[marketdata.Series]map[int64]marketdata.Candle{},
		coverage: map[marketdata.Series][]marketdata.Range{},
	}
}

func (m *memStore) UpsertCandles(_ context.Context, cs []marketdata.Candle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range cs {
		s := marketdata.Series{InstrumentID: c.InstrumentID, TF: c.TF}
		if m.candles[s] == nil {
			m.candles[s] = map[int64]marketdata.Candle{}
		}
		if old, ok := m.candles[s][c.T]; !ok || c.Rev >= old.Rev {
			m.candles[s][c.T] = c
		}
	}
	return nil
}

func (m *memStore) Candles(_ context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Candle
	for _, c := range m.candles[marketdata.Series{InstrumentID: r.InstrumentID, TF: r.TF}] {
		if c.T >= r.From && c.T < r.To {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b marketdata.Candle) int { return cmp.Compare(a.T, b.T) })
	return out[max(0, len(out)-r.Limit):], nil
}

func (m *memStore) LastCandleT(_ context.Context, id int32, tf marketdata.Timeframe) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last int64
	for t := range m.candles[marketdata.Series{InstrumentID: id, TF: tf}] {
		last = max(last, t)
	}
	return last, nil
}

func (m *memStore) Coverage(_ context.Context, s marketdata.Series, r marketdata.Range) ([]marketdata.Range, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Range
	for _, c := range m.coverage[s] {
		if c.From < r.To && c.To > r.From {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) AddCoverage(_ context.Context, s marketdata.Series, r marketdata.Range) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.From >= r.To {
		return nil
	}
	kept := []marketdata.Range{}
	for _, c := range m.coverage[s] {
		if c.From <= r.To && c.To >= r.From {
			r.From, r.To = min(r.From, c.From), max(r.To, c.To)
		} else {
			kept = append(kept, c)
		}
	}
	kept = append(kept, r)
	slices.SortFunc(kept, func(a, b marketdata.Range) int { return cmp.Compare(a.From, b.From) })
	m.coverage[s] = kept
	return nil
}

func (m *memStore) UpsertInstruments(_ context.Context, ins []marketdata.Instrument) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, in := range ins {
		i := slices.IndexFunc(m.instruments, func(x marketdata.Instrument) bool { return x.Key() == in.Key() })
		if i < 0 {
			in.ID = int32(len(m.instruments) + 1) //nolint:gosec // a handful of test instruments
			m.instruments = append(m.instruments, in)
		} else {
			in.ID = m.instruments[i].ID
			m.instruments[i] = in
		}
	}
	return nil
}

func (m *memStore) Instrument(_ context.Context, source, symbol string) (marketdata.Instrument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, in := range m.instruments {
		if in.Source == source && in.Symbol == symbol {
			return in, nil
		}
	}
	return marketdata.Instrument{}, fmt.Errorf("%s:%s: %w", source, symbol, marketdata.ErrNotFound)
}

func (m *memStore) SourceInstruments(_ context.Context, source string) ([]marketdata.Instrument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Instrument
	for _, in := range m.instruments {
		if in.Source == source {
			out = append(out, in)
		}
	}
	slices.SortFunc(out, func(a, b marketdata.Instrument) int { return cmp.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

func (m *memStore) SearchInstruments(context.Context, marketdata.InstrumentQuery) ([]marketdata.Instrument, error) {
	panic("not used by core tests")
}

func (m *memStore) AddGap(_ context.Context, g marketdata.Gap) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gaps = append(m.gaps, g)
	return nil
}

func (m *memStore) OpenGaps(ctx context.Context, s marketdata.Series) ([]marketdata.Gap, error) {
	all, _ := m.PendingGaps(ctx)
	return slices.DeleteFunc(all, func(g marketdata.Gap) bool { return g.Series != s }), nil
}

func (m *memStore) UnrecoverableGaps(_ context.Context, s marketdata.Series, r marketdata.Range) ([]marketdata.Gap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Gap
	for _, g := range m.gaps {
		if g.Series == s && g.Status == marketdata.GapUnrecoverable && g.From < r.To && g.To > r.From {
			out = append(out, g)
		}
	}
	slices.SortStableFunc(out, func(a, b marketdata.Gap) int { return cmp.Compare(a.From, b.From) })
	return out, nil
}

func (m *memStore) PendingGaps(context.Context) ([]marketdata.Gap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Gap
	for _, g := range m.gaps {
		if g.Status == marketdata.GapPending {
			out = append(out, g)
		}
	}
	slices.SortStableFunc(out, func(a, b marketdata.Gap) int { return cmp.Compare(a.From, b.From) })
	return out, nil
}

func (m *memStore) SetGapStatus(_ context.Context, gapID id.ID, status marketdata.GapStatus, at int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.gaps {
		if m.gaps[i].ID == gapID {
			m.gaps[i].Status, m.gaps[i].UpdatedAt = status, at
			return nil
		}
	}
	return marketdata.ErrNotFound
}
