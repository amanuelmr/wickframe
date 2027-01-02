// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package postgres_test

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // the pgx database/sql driver
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/postgres"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
	"github.com/amanuelmr/wickframe/internal/workspace"
	"github.com/amanuelmr/wickframe/migrations"
)

// CI also runs postgres:16-alpine, the oldest supported server.
var image = cmp.Or(os.Getenv("WICKFRAME_TEST_POSTGRES_IMAGE"), "postgres:18-alpine")

// startPostgres starts one server and returns a function that creates a fresh,
// empty database on it for each caller.
func startPostgres(t *testing.T) func(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	provider, err := testcontainers.NewDockerProvider()
	if err == nil {
		defer func() { _ = provider.Close() }()
		err = provider.Health(ctx)
	}
	if err != nil {
		t.Skipf("Docker is not available, so the PostgreSQL store tests are skipped (%v)", err)
	}
	ctr, err := tcpostgres.Run(ctx, image, tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	t.Logf("testing against %s", image)
	admin, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int64
	return func(t *testing.T) string {
		t.Helper()
		name := fmt.Sprintf("test_%d", n.Add(1))
		conn, err := pgx.Connect(t.Context(), admin)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(context.Background()) }()
		if _, err := conn.Exec(t.Context(), "CREATE DATABASE "+name); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(admin)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/" + name
		return u.String()
	}
}

func TestContract(t *testing.T) {
	newDatabase := startPostgres(t)
	newStore := func(t *testing.T) *postgres.Store {
		s, err := postgres.Open(t.Context(), newDatabase(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		return s
	}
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
	t.Run("the audit log is append-only", func(t *testing.T) {
		dsn := newDatabase(t)
		s, err := postgres.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(t.Context(), audit.Entry{ID: id.New(time.UnixMilli(storetest.T0)), Action: audit.SignIn, Outcome: audit.Success}); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		for _, stmt := range []string{"UPDATE audit_log SET target = 'x'", "DELETE FROM audit_log", "TRUNCATE audit_log"} {
			if _, err := db.ExecContext(t.Context(), stmt); err == nil || !strings.Contains(err.Error(), "append-only") {
				t.Errorf("%s = %v, want refused", stmt, err)
			}
		}
	})
	t.Run("an alert's commit never lands after a pause that committed first", func(t *testing.T) {
		dsn := newDatabase(t)
		s, err := postgres.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		owner := id.New(time.UnixMilli(storetest.T0))
		a := alert.Alert{
			ID: id.New(time.UnixMilli(storetest.T0 + 1)), Name: "a", Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.EveryTime,
			Rearm: time.Minute, Enabled: true, Version: 1, CreatedAt: storetest.T0, UpdatedAt: storetest.T0,
			Condition: alert.Condition{Op: alert.GreaterThan, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: 1}},
		}
		if err := s.CreateAlert(t.Context(), owner, a); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		pause, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pause.ExecContext(t.Context(), "UPDATE alerts SET enabled = false WHERE id = $1", a.ID[:]); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- s.Commit(context.Background(), alert.Commit{
				Events:      []alert.Event{{ID: id.New(time.UnixMilli(storetest.T0 + 2)), Alert: a.ID, BarT: storetest.T0, FiredAt: storetest.T0}},
				At:          storetest.T0,
				Generations: map[id.ID]int32{a.ID: 0},
			})
		}()
		// Let the commit reach the alert's row, where it waits, before the
		// pause commits.
		for waiting := 0; waiting == 0 && len(done) == 0; time.Sleep(10 * time.Millisecond) {
			if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM pg_locks WHERE NOT granted").Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		if err := pause.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if es, err := s.Events(t.Context(), owner, a.ID, id.ID{}, 10); err != nil || len(es) != 0 {
			t.Errorf("events = %d, %v; want none, as the alert was paused first", len(es), err)
		}
	})
	t.Run("failed queries are counted, cancelled ones not", func(t *testing.T) {
		dsn := newDatabase(t)
		s, err := postgres.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		var failed atomic.Int32
		s.CountErrors(func() { failed.Add(1) })
		owner := id.New(time.UnixMilli(storetest.T0))
		if _, err := s.Layouts(t.Context(), owner, "", 10); err != nil || failed.Load() != 0 {
			t.Fatalf("a query that succeeds: %v, counted %d", err, failed.Load())
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.Layouts(cancelled, owner, "", 10); err == nil || failed.Load() != 0 {
			t.Errorf("a cancelled query: %v, counted %d, want an error not counted", err, failed.Load())
		}
		admin, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = admin.Close() }()
		if _, err := admin.ExecContext(t.Context(), "DROP TABLE layouts CASCADE"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Layouts(t.Context(), owner, "", 10); err == nil || failed.Load() != 1 {
			t.Errorf("a query the server fails: %v, counted %d, want an error counted once", err, failed.Load())
		}
	})
	t.Run("concurrent claims never share a delivery", func(t *testing.T) {
		s, err := postgres.Open(t.Context(), newDatabase(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		owner := id.New(time.UnixMilli(storetest.T0))
		a := alert.Alert{
			ID: id.New(time.UnixMilli(storetest.T0 + 1)), Name: "a", Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.EveryTime,
			Rearm: time.Minute, Enabled: true, Version: 1, CreatedAt: storetest.T0, UpdatedAt: storetest.T0,
			Condition: alert.Condition{Op: alert.GreaterThan, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: 1}},
		}
		if err := s.CreateAlert(t.Context(), owner, a); err != nil {
			t.Fatal(err)
		}
		const n = 200
		events := make([]alert.Event, n)
		for i := range events {
			events[i] = alert.Event{ID: id.New(time.UnixMilli(storetest.T0 + 2 + int64(i))), Alert: a.ID, BarT: storetest.T0 + int64(i), FiredAt: storetest.T0}
		}
		if err := s.Commit(t.Context(), alert.Commit{Events: events, At: storetest.T0, Generations: map[id.ID]int32{a.ID: 0}}); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		seen := map[id.ID]int{}
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for {
					ds, err := s.Claim(context.Background(), storetest.T0, storetest.T0+1000, 7)
					if err != nil {
						t.Error(err)
						return
					}
					if len(ds) == 0 {
						return
					}
					mu.Lock()
					for _, d := range ds {
						seen[d.ID]++
					}
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		for d, k := range seen {
			if k != 1 {
				t.Errorf("delivery %s claimed %d times", d, k)
			}
		}
		if len(seen) != n {
			t.Errorf("claimed %d deliveries, want %d", len(seen), n)
		}
	})
	unmigrated := func(t *testing.T) *postgres.Store {
		s, err := postgres.Open(t.Context(), newDatabase(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	t.Run("schema", func(t *testing.T) {
		storetest.TestSchema(t, func(t *testing.T) storetest.Schema { return unmigrated(t) })
	})
	t.Run("session hours migration", func(t *testing.T) {
		storetest.TestSessionHoursMigration(t, func(t *testing.T) storetest.SessionHoursStore { return unmigrated(t) })
	})
	t.Run("migration puts drawings saved before layouts in one", func(t *testing.T) {
		dsn := newDatabase(t)
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.Postgres)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.UpTo(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		// As #35 wrote them: seven on BTCUSDT and an older one on ETHUSDT.
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO drawings (id, owner_id, instrument_key, tool, anchors, style, text, v, z, locked, hidden, version, updated_at)
			SELECT gen_random_uuid(), $1, CASE WHEN i = 8 THEN 'binance:ETHUSDT' ELSE 'binance:BTCUSDT' END, 'horizontal_line',
				'[{"t":1,"p":1}]', '{"color":"ink","width":1,"dash":false}', '', 1, i, false, false, 1, 100 - i
			FROM generate_series(1, 8) AS i`, identity.PersonalOwner.String()); err != nil {
			t.Fatal(err)
		}
		s, err := postgres.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		for range 2 {
			if err := s.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ls, err := workspace.NewService(s, clock.System{}).Layouts(t.Context(), identity.PersonalOwner, "", 50, func(context.Context) string {
			t.Error("made a first layout although the migration made one")
			return "fake:DEMO"
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(ls) != 1 || ls[0].Name != "Untitled" || !ls[0].Default || ls[0].Drawings != 8 {
			t.Fatalf("layouts = %+v, want one default Untitled with all 8 drawings", ls)
		}
		if !strings.Contains(string(ls[0].Doc), `"instrument": "binance:BTCUSDT"`) {
			t.Errorf("doc = %s, want it open on binance:BTCUSDT, where the drawing changed last is", ls[0].Doc)
		}
	})
}
