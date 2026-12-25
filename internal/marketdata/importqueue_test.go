// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/csvimport"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

func TestAnUploadIsCheckedThenImportedOnceStartedAndDroppedWhenIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newMemStore()
		clk := clock.System{}
		q := marketdata.NewImportQueue(marketdata.NewImporter(store, store, clk), clk, slog.New(slog.DiscardHandler))
		ctx := t.Context()
		go func() { _ = q.Run(ctx) }()
		owner, stranger := id.New(clk.Now()), id.New(clk.Now())
		file := "time,open,high,low,close,volume\n1999-12-31T23:59:00Z,1,2,0.5,1.5,10\n1999-12-31T23:59:00Z,1,2,0.5,1.5,10\n"
		req := marketdata.ImportRequest{Instrument: "csv:OLD", TF: marketdata.TF1m, Layout: csvimport.Wickframe}

		j, err := q.Check(ctx, owner, strings.NewReader(file), req)
		if err != nil || j.Status != marketdata.ImportChecked || j.Report.Rows != 1 || j.Report.BadRows != 1 {
			t.Fatalf("check = %+v, %v", j, err)
		}
		if _, err := q.Job(stranger, j.ID); !errors.Is(err, marketdata.ErrNotFound) {
			t.Errorf("another user's view = %v, want ErrNotFound", err)
		}
		if _, err := q.Start(owner, j.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Start(owner, j.ID, true); !errors.Is(err, marketdata.ErrImportStarted) {
			t.Errorf("a second start = %v, want ErrImportStarted", err)
		}
		synctest.Wait()
		if got, _ := q.Job(owner, j.ID); got.Status != marketdata.ImportDone || got.Written != 1 || got.Report.Imported != 1 {
			t.Fatalf("after running: %+v", got)
		}

		refused, _ := q.Check(ctx, owner, strings.NewReader(file), req)
		if _, err := q.Start(owner, refused.ID, false); !errors.Is(err, marketdata.ErrBadFile) {
			t.Errorf("starting a file with a bad row, not skipped = %v, want ErrBadFile", err)
		}
		if got, _ := q.Job(owner, refused.ID); got.Status != marketdata.ImportChecked {
			t.Errorf("a refused start left it %s, want it checked, to start with skipBad", got.Status)
		}

		time.Sleep(time.Hour + time.Minute)
		synctest.Wait()
		if _, err := q.Job(owner, j.ID); !errors.Is(err, marketdata.ErrNotFound) {
			t.Errorf("an import idle for an hour = %v, want dropped", err)
		}
	})
}

func TestAFileThatCannotBeReadIsNotKept(t *testing.T) {
	store := newMemStore()
	q := marketdata.NewImportQueue(marketdata.NewImporter(store, store, clock.System{}), clock.System{}, slog.New(slog.DiscardHandler))
	_, err := q.Check(t.Context(), id.ID{}, strings.NewReader("time,price\n"), marketdata.ImportRequest{Instrument: "csv:X", TF: marketdata.TF1m, Layout: csvimport.Wickframe})
	if !errors.Is(err, marketdata.ErrBadFile) {
		t.Errorf("check = %v, want ErrBadFile", err)
	}
}
