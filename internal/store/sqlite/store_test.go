// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "wickframe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestContract(t *testing.T) {
	t.Run("candles", func(t *testing.T) {
		storetest.TestCandles(t, func(t *testing.T) marketdata.CandleRepository { return newStore(t) })
	})
	t.Run("candle exports", func(t *testing.T) {
		storetest.TestCandleExports(t, func(t *testing.T) storetest.ExportRepository { return newStore(t) })
	})
	t.Run("corporate actions", func(t *testing.T) {
		storetest.TestCorporateActions(t, func(t *testing.T) marketdata.CorporateActionRepository { return newStore(t) })
	})
	t.Run("history reads", func(t *testing.T) {
		storetest.TestHistoryReads(t, func(t *testing.T) storetest.HistoryRepository { return newStore(t) })
	})
	t.Run("instruments", func(t *testing.T) {
		storetest.TestInstruments(t, func(t *testing.T) marketdata.InstrumentRepository { return newStore(t) })
	})
	t.Run("coverage", func(t *testing.T) {
		storetest.TestCoverage(t, func(t *testing.T) marketdata.CoverageRepository { return newStore(t) })
	})
	t.Run("gaps", func(t *testing.T) {
		storetest.TestGaps(t, func(t *testing.T) marketdata.GapRepository { return newStore(t) })
	})
	t.Run("drawings", func(t *testing.T) {
		storetest.TestDrawings(t, func(t *testing.T) workspace.Repository { return newStore(t) })
	})
	t.Run("layouts", func(t *testing.T) {
		storetest.TestLayouts(t, func(t *testing.T) workspace.Repository { return newStore(t) })
	})
	t.Run("watchlists", func(t *testing.T) {
		storetest.TestWatchlists(t, func(t *testing.T) workspace.Repository { return newStore(t) })
	})
	t.Run("sources", func(t *testing.T) {
		storetest.TestSources(t, func(t *testing.T) marketdata.SourceRepository { return newStore(t) })
	})
	t.Run("users", func(t *testing.T) {
		storetest.TestUsers(t, func(t *testing.T) identity.Repository { return newStore(t) })
	})
	t.Run("tokens", func(t *testing.T) {
		storetest.TestTokens(t, func(t *testing.T) identity.Repository { return newStore(t) })
	})
	t.Run("factors", func(t *testing.T) {
		storetest.TestFactors(t, func(t *testing.T) identity.Repository { return newStore(t) })
	})
	t.Run("shares", func(t *testing.T) {
		storetest.TestShares(t, func(t *testing.T) storetest.ShareStore { return newStore(t) })
	})
	t.Run("alerts", func(t *testing.T) {
		storetest.TestAlerts(t, func(t *testing.T) alert.Repository { return newStore(t) })
	})
	t.Run("outbox", func(t *testing.T) {
		storetest.TestOutbox(t, func(t *testing.T) storetest.OutboxStore { return newStore(t) })
	})
	t.Run("system events", func(t *testing.T) {
		storetest.TestSystemEvents(t, func(t *testing.T) storetest.OutboxStore { return newStore(t) })
	})
	t.Run("channels", func(t *testing.T) {
		storetest.TestChannels(t, func(t *testing.T) storetest.OutboxStore { return newStore(t) })
	})
	t.Run("scripts", func(t *testing.T) {
		storetest.TestScripts(t, func(t *testing.T) script.Repository { return newStore(t) })
	})
	t.Run("audit", func(t *testing.T) {
		storetest.TestAudit(t, func(t *testing.T) audit.Repository { return newStore(t) })
	})
	t.Run("sessions", func(t *testing.T) {
		storetest.TestSessions(t, func(t *testing.T, clk clock.Clock) storetest.SessionStore { return newStore(t).Sessions(clk) })
	})
	unmigrated := func(t *testing.T) *Store {
		s, err := Open(t.Context(), filepath.Join(t.TempDir(), "wickframe.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	t.Run("schema", func(t *testing.T) {
		storetest.TestSchema(t, func(t *testing.T) storetest.Schema { return unmigrated(t) })
	})
	t.Run("session hours migration", func(t *testing.T) {
		storetest.TestSessionHoursMigration(t, func(t *testing.T) storetest.SessionHoursStore { return unmigrated(t) })
	})
}

func TestConnectionSettings(t *testing.T) {
	s := newStore(t)
	for _, tt := range []struct{ pragma, want string }{
		{"journal_mode", "wal"},
		{"foreign_keys", "1"},
		{"busy_timeout", "5000"},
		{"synchronous", "1"}, // NORMAL
	} {
		var got string
		if err := s.read.QueryRowContext(t.Context(), "PRAGMA "+tt.pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("PRAGMA %s = %s, want %s", tt.pragma, got, tt.want)
		}
	}
	if n := s.write.Stats().MaxOpenConnections; n != 1 {
		t.Errorf("writer pool allows %d connections, want 1", n)
	}
	if _, err := s.read.ExecContext(t.Context(), "DELETE FROM candles"); err == nil {
		t.Error("a write through the read pool succeeded, want query_only to reject it")
	}
}

func BenchmarkHistoryReads(b *testing.B) {
	s, err := Open(b.Context(), filepath.Join(b.TempDir(), "wickframe.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(b.Context()); err != nil {
		b.Fatal(err)
	}
	storetest.BenchmarkHistoryReads(b, s)
}

func TestTheAuditLogIsAppendOnly(t *testing.T) {
	s := newStore(t)
	if err := s.Append(t.Context(), audit.Entry{ID: id.New(time.UnixMilli(storetest.T0)), Action: audit.SignIn, Outcome: audit.Success}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"UPDATE audit_log SET target = 'x'", "DELETE FROM audit_log"} {
		if _, err := s.write.ExecContext(t.Context(), stmt); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s = %v, want refused", stmt, err)
		}
	}
}

func TestFailedStatementsAreCountedButCancelledOnesAreNot(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	var failed int
	s.CountErrors(func() { failed++ })
	if _, err := s.Layouts(t.Context(), id.New(time.UnixMilli(1)), "", 10); err != nil || failed != 0 {
		t.Fatalf("a query that succeeds: %v, counted %d", err, failed)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Layouts(cancelled, id.New(time.UnixMilli(1)), "", 10); err == nil || failed != 0 {
		t.Errorf("a cancelled query: %v, counted %d, want an error not counted", err, failed)
	}
	_ = s.Close()
	if _, err := s.Layouts(t.Context(), id.New(time.UnixMilli(1)), "", 10); err == nil || failed != 1 {
		t.Errorf("a query on a closed database: %v, counted %d, want an error counted once", err, failed)
	}
}
