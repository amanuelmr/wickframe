// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
	"slices"
)

// CatalogueDiff lists the symbols a catalogue sync added, delisted or changed.
type CatalogueDiff struct {
	New, Delisted, Changed []string
}

// SyncCatalogue stores a connector's instruments under a source slug.
// Instruments the connector no longer lists are kept and marked delisted, so
// their stored candles stay attached to them.
func SyncCatalogue(ctx context.Context, repo InstrumentRepository, source string, c Connector) (CatalogueDiff, error) {
	listed, err := c.Instruments(ctx)
	if err != nil {
		return CatalogueDiff{}, fmt.Errorf("sync %s catalogue: %w", source, err)
	}
	stored, err := repo.SourceInstruments(ctx, source)
	if err != nil {
		return CatalogueDiff{}, fmt.Errorf("sync %s catalogue: %w", source, err)
	}
	old := make(map[string]Instrument, len(stored))
	for _, in := range stored {
		old[in.Symbol] = in
	}
	var diff CatalogueDiff
	var upserts []Instrument
	for _, in := range listed {
		in.Source = source
		prev, ok := old[in.Symbol]
		delete(old, in.Symbol)
		prev.ID = 0
		switch {
		case !ok:
			diff.New = append(diff.New, in.Symbol)
		case prev == in:
			continue
		case in.Status == StatusDelisted:
			diff.Delisted = append(diff.Delisted, in.Symbol)
		default:
			diff.Changed = append(diff.Changed, in.Symbol)
		}
		upserts = append(upserts, in)
	}
	for _, in := range old {
		if in.Status != StatusDelisted {
			in.Status = StatusDelisted
			diff.Delisted = append(diff.Delisted, in.Symbol)
			upserts = append(upserts, in)
		}
	}
	if err := repo.UpsertInstruments(ctx, upserts); err != nil {
		return CatalogueDiff{}, fmt.Errorf("sync %s catalogue: %w", source, err)
	}
	slices.Sort(diff.New)
	slices.Sort(diff.Delisted)
	slices.Sort(diff.Changed)
	return diff, nil
}

// StreamSubs returns subscriptions in tf for the active instruments. Halted
// and delisted ones send nothing, and a connection carrying only those would
// be taken for dead.
func StreamSubs(instruments []Instrument, tf Timeframe) []StreamSub {
	var subs []StreamSub
	for _, in := range instruments {
		if in.Status == StatusActive {
			subs = append(subs, StreamSub{Symbol: in.Symbol, TF: tf})
		}
	}
	return subs
}
