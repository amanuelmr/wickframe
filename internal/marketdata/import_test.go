// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

var importNow = time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)

// minutes returns a Wickframe CSV of 1m bars at the given minutes past
// midnight on 2026-01-01.
func minutes(at ...int) string {
	var b strings.Builder
	b.WriteString("time,open,high,low,close,volume\n")
	for _, m := range at {
		fmt.Fprintf(&b, "2026-01-01T00:%02d:00Z,1.25,1.5,1,1.125,10\n", m)
	}
	return b.String()
}

func TestAnImportReportsEachBadRowByLineAndImportsNothingUnlessSkipped(t *testing.T) {
	file := "time,open,high,low,close,volume\n" +
		"2026-01-01T00:00:00Z,1,2,0.5,1.5,10\n" + // 2
		"2026-01-01T00:00:00Z,1,2,0.5,1.5,10\n" + // 3 a second bar at the same time
		"2026-01-01T00:02:30Z,1,2,0.5,1.5,10\n" + // 4 off the 1m grid
		"2026-01-01T00:03:00Z,1,2,1.2,1.5,10\n" + // 5 low above the open
		"2026-01-01T00:05:00Z,1,2,0.5,1.5,10\n" + // 6, after a gap
		"2026-01-01T00:04:00Z,1,2,0.5,1.5,10\n" + // 7 out of order
		"2026-01-01T00:59:00Z,1,2,0.5,1.5,10\n" + // 8 closes at 01:00, now
		"2026-01-01T01:00:00Z,1,2,0.5,1.5,10\n" + // 9 still forming
		"2026-01-01T00:59:30,1,2,0.5,1.5,10\n" // 10 no zone
	store := newMemStore()
	im := marketdata.NewImporter(store, store, clock.NewFake(importNow))
	req := marketdata.ImportRequest{Instrument: "csv:EURUSD", TF: marketdata.TF1m, Layout: csvimport.Wickframe}
	rep, err := im.Check(t.Context(), strings.NewReader(file), int64(len(file)), req)
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]int, 0, len(rep.Bad))
	for _, b := range rep.Bad {
		lines = append(lines, b.Line)
	}
	if fmt.Sprint(lines) != "[3 4 5 7 9 10]" || rep.BadRows != 6 || rep.Rows != 3 || rep.From != 1_767_225_600_000 || rep.To != 1_767_229_140_000 || len(rep.First) != 3 {
		t.Fatalf("report %+v, want bad lines 3 4 5 7 9 10 and three good bars", rep)
	}
	if !strings.Contains(rep.Bad[0].Reason, "after line 2") || !strings.Contains(rep.Bad[3].Reason, "oldest first") {
		t.Errorf("reasons %+v", rep.Bad)
	}

	if _, err := im.Import(t.Context(), strings.NewReader(file), int64(len(file)), req, nil); !errors.Is(err, marketdata.ErrBadFile) {
		t.Fatalf("import = %v, want ErrBadFile", err)
	}
	if _, err := store.Instrument(t.Context(), "csv", "EURUSD"); !errors.Is(err, marketdata.ErrNotFound) {
		t.Errorf("a refused file made its instrument: %v", err)
	}

	req.SkipBad = true
	rep, err = im.Import(t.Context(), strings.NewReader(file), int64(len(file)), req, nil)
	if err != nil || rep.Imported != 3 {
		t.Fatalf("import skipping bad rows = %+v, %v, want 3 bars", rep, err)
	}
	in, err := store.Instrument(t.Context(), "csv", "EURUSD")
	if err != nil || in.TickSize != 0.1 {
		t.Fatalf("instrument %+v, %v, want made with the prices' step", in, err)
	}
	cs, _ := store.Candles(t.Context(), marketdata.CandleRange{InstrumentID: in.ID, TF: marketdata.TF1m, To: importNow.UnixMilli(), Limit: 100})
	times := make([]string, 0, len(cs))
	for _, c := range cs {
		if !c.Imported {
			t.Errorf("bar %d not marked imported", c.T)
		}
		times = append(times, time.UnixMilli(c.T).UTC().Format("15:04"))
	}
	if fmt.Sprint(times) != "[00:00 00:05 00:59]" {
		t.Errorf("stored %v, want the good bars only, with the gaps left empty", times)
	}

	coarse := "time,open,high,low,close,volume\n2026-01-01T00:10:00Z,2,3,1,2,10\n"
	if _, err := im.Import(t.Context(), strings.NewReader(coarse), int64(len(coarse)), req, nil); err != nil {
		t.Fatal(err)
	}
	if in, _ := store.Instrument(t.Context(), "csv", "EURUSD"); in.TickSize != 0.1 {
		t.Errorf("tick after a file of whole prices = %v, want 0.1 kept", in.TickSize)
	}
}

func TestDailyAndLongerBarsOpenOnTheirUTCBoundary(t *testing.T) {
	store := newMemStore()
	im := marketdata.NewImporter(store, store, clock.NewFake(importNow))
	file := "time,open,high,low,close,volume\n2025-12-01T00:00:00Z,1,2,0.5,1.5,10\n2025-12-02T05:00:00Z,1,2,0.5,1.5,10\n"
	for tf, bad := range map[marketdata.Timeframe]string{marketdata.TF1D: "[3]", marketdata.TF1M: "[3]", marketdata.TF1W: "[3]"} {
		rep, err := im.Check(t.Context(), strings.NewReader(file), int64(len(file)), marketdata.ImportRequest{Instrument: "csv:X", TF: tf, Layout: csvimport.Wickframe})
		lines := make([]int, 0, len(rep.Bad))
		for _, b := range rep.Bad {
			lines = append(lines, b.Line)
		}
		if err != nil || fmt.Sprint(lines) != bad {
			t.Errorf("%s: bad lines %v, %v, want %s", tf, lines, err, bad)
		}
	}
}

func TestAnImportWritesInBatchesAndReportsProgress(t *testing.T) {
	var b strings.Builder
	b.WriteString("time,open,high,low,close,volume\n")
	for m := range 2500 {
		fmt.Fprintf(&b, "%d,1.25,1.25,1.25,1.25,0\n", importNow.Add(-time.Duration(2500-m)*time.Minute).UnixMilli())
	}
	file := b.String()
	store := newMemStore()
	if err := store.UpsertInstruments(t.Context(), []marketdata.Instrument{{Source: "kraken", Symbol: "XBTUSD", TickSize: 0.1}}); err != nil {
		t.Fatal(err)
	}
	im := marketdata.NewImporter(store, store, clock.NewFake(importNow))
	var calls []string
	rep, err := im.Import(t.Context(), strings.NewReader(file), int64(len(file)), marketdata.ImportRequest{Instrument: "kraken:XBTUSD", TF: marketdata.TF1m, Layout: csvimport.Wickframe},
		func(written, of int) { calls = append(calls, fmt.Sprintf("%d/%d", written, of)) })
	if err != nil || rep.Imported != 2500 || fmt.Sprint(calls) != "[1000/2500 2000/2500 2500/2500]" {
		t.Errorf("import = %+v, %v, progress %v", rep, err, calls)
	}
	if in, _ := store.Instrument(t.Context(), "kraken", "XBTUSD"); in.TickSize != 0.1 {
		t.Errorf("a source's instrument changed: %+v", in)
	}
}

func TestAnImportNeedsAKnownInstrumentOutsideTheCSVSource(t *testing.T) {
	store := newMemStore()
	im := marketdata.NewImporter(store, store, clock.NewFake(importNow))
	file := minutes(0)
	for _, key := range []string{"kraken:XBTUSD", "EURUSD"} {
		if _, err := im.Check(t.Context(), strings.NewReader(file), int64(len(file)), marketdata.ImportRequest{Instrument: key, TF: marketdata.TF1m, Layout: csvimport.Wickframe}); !errors.Is(err, marketdata.ErrBadFile) {
			t.Errorf("%s: %v, want ErrBadFile", key, err)
		}
	}
}
