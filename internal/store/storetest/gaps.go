// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestGaps runs the GapRepository contract. newRepo must return an empty,
// migrated store each time it is called.
func TestGaps(t *testing.T, newRepo func(t *testing.T) marketdata.GapRepository) {
	series := marketdata.Series{InstrumentID: 42, TF: marketdata.TF1m}
	other := marketdata.Series{InstrumentID: 7, TF: marketdata.TF1m}
	gap := func(s marketdata.Series, from, to int64) marketdata.Gap {
		return marketdata.Gap{
			ID: id.New(time.UnixMilli(T0)), Series: s, Range: marketdata.Range{From: from, To: to},
			Reason: marketdata.GapDisconnect, Status: marketdata.GapPending, UpdatedAt: T0,
		}
	}
	add := func(t *testing.T, repo marketdata.GapRepository, gs ...marketdata.Gap) {
		t.Helper()
		for _, g := range gs {
			if err := repo.AddGap(t.Context(), g); err != nil {
				t.Fatalf("AddGap(%+v): %v", g, err)
			}
		}
	}
	check := func(t *testing.T, got []marketdata.Gap, err error, want ...marketdata.Gap) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("gaps differ (-want +got):\n%s", diff)
		}
	}

	t.Run("lists a series' open gaps, oldest first", func(t *testing.T) {
		repo := newRepo(t)
		late, early, elsewhere := gap(series, 300, 400), gap(series, 100, 200), gap(other, 150, 250)
		add(t, repo, late, early, elsewhere)
		got, err := repo.OpenGaps(t.Context(), series)
		check(t, got, err, early, late)
		got, err = repo.PendingGaps(t.Context())
		check(t, got, err, early, elsewhere, late)
	})

	t.Run("a gap marked backfilled or unrecoverable is no longer open", func(t *testing.T) {
		repo := newRepo(t)
		done, lost, open := gap(series, 100, 200), gap(series, 200, 300), gap(series, 300, 400)
		add(t, repo, done, lost, open)
		for _, set := range []struct {
			g      marketdata.Gap
			status marketdata.GapStatus
		}{{done, marketdata.GapBackfilled}, {lost, marketdata.GapUnrecoverable}} {
			if err := repo.SetGapStatus(t.Context(), set.g.ID, set.status, T0+1); err != nil {
				t.Fatalf("SetGapStatus(%s): %v", set.status, err)
			}
		}
		got, err := repo.OpenGaps(t.Context(), series)
		check(t, got, err, open)
		got, err = repo.PendingGaps(t.Context())
		check(t, got, err, open)
	})

	t.Run("lists a series' unrecoverable gaps that overlap a range, oldest first", func(t *testing.T) {
		repo := newRepo(t)
		before, late, early, after, open, elsewhere := gap(series, 0, 100), gap(series, 250, 400), gap(series, 50, 150), gap(series, 300, 400), gap(series, 120, 130), gap(other, 120, 130)
		before.Status, late.Status, early.Status, elsewhere.Status = marketdata.GapUnrecoverable, marketdata.GapUnrecoverable, marketdata.GapUnrecoverable, marketdata.GapUnrecoverable
		after.Status = marketdata.GapBackfilled
		add(t, repo, before, late, early, after, open, elsewhere)
		got, err := repo.UnrecoverableGaps(t.Context(), series, marketdata.Range{From: 100, To: 300})
		check(t, got, err, early, late)
	})

	t.Run("marking an unknown gap is ErrNotFound", func(t *testing.T) {
		repo := newRepo(t)
		err := repo.SetGapStatus(t.Context(), id.New(time.UnixMilli(T0)), marketdata.GapBackfilled, T0)
		if !errors.Is(err, marketdata.ErrNotFound) {
			t.Errorf("SetGapStatus = %v, want ErrNotFound", err)
		}
	})
}
