// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/backup"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// drillKey is the secret key of the drill's servers, which a restore needs to
// read the channel's secret.
var drillKey = base64.StdEncoding.EncodeToString(make([]byte, 32))

// runRestoreDrill seeds a server's database through the API, backs it up with
// and without market data, restores each backup into a fresh database and
// checks that every table holds the same rows and that a server on it signs its
// users in; then it runs the store contract on restored empty databases. newDatabase returns the
// settings of a new, empty database; tables lists a database's tables.
func runRestoreDrill(t *testing.T, newDatabase func(t *testing.T) map[string]any, open func(t *testing.T, set map[string]any) *sql.DB, tables string) {
	settings := func(set map[string]any) map[string]any {
		all := map[string]any{"mode": "server", "security.secretKey": drillKey}
		maps.Copy(all, set)
		return all
	}
	source := newDatabase(t)
	s := startServer(t, settings(source))
	admin := s.setUp(t)
	addAnn(admin)
	var layouts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	admin.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, &layouts)
	admin.must(http.StatusOK, http.MethodPost, "/api/v1/drawings:batchUpdate", map[string]any{
		"layout": layouts.Items[0].ID, "instrument": "fake:DEMO",
		"upserts": []any{map[string]any{
			"id": "019b4a6e-0000-7000-8000-0000000000d1", "tool": "horizontal_line", "anchors": []any{map[string]any{"t": 0, "p": 1}},
			"style": map[string]any{"color": "ink", "width": 1, "dash": false}, "v": 1, "z": 0, "locked": false, "hidden": false, "version": 0,
		}, map[string]any{
			"id": "019b4a6e-0000-7000-8000-0000000000d2", "tool": "parallel_channel",
			"anchors": []any{map[string]any{"t": 0, "p": 1}, map[string]any{"t": 60_000, "p": 2}, map[string]any{"t": 0, "p": 1.5}},
			"style":   map[string]any{"color": "ink", "width": 1, "dash": false}, "v": 1, "z": 1, "locked": false, "hidden": false, "version": 0,
		}},
	}, nil)
	var ch struct {
		ID string `json:"id"`
	}
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/notification-channels", map[string]any{
		"kind": "ntfy", "name": "phone", "settings": map[string]string{"server": "https://ntfy.invalid", "topic": "t"}, "secrets": map[string]string{"token": "tk_drill"},
	}, &ch)
	withChannel := maps.Clone(demoAlert)
	withChannel["channels"] = []string{ch.ID}
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/alerts", withChannel, nil)
	var tok struct {
		Secret string `json:"secret"`
	}
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "bot", "scopes": []string{"read"}}, &tok)
	cfg := func(set map[string]any) Options { return options(t, t.TempDir(), settings(set)) }
	st, _, closeStore, err := openDatabase(t.Context(), cfg(source).Config, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	err = st.UpsertCandles(t.Context(), []marketdata.Candle{storetest.Bar(0), storetest.Bar(1), storetest.Bar(2)})
	if err = errors.Join(err, closeStore()); err != nil {
		t.Fatal(err)
	}
	db := open(t, source)
	if count(t, db, "candles") == 0 {
		t.Fatal("no candles to back up")
	}

	// One backup while the server runs, which restore must refuse to replace;
	// the others once it stopped, so its deliveries cannot change the rows
	// between a backup and the comparison.
	dir := t.TempDir()
	online := filepath.Join(dir, "online.tar.gz")
	if _, err := Backup(t.Context(), cfg(source).Config, "test", online, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), cfg(source).Config, online, true); !errors.Is(err, backup.ErrInUse) {
		t.Errorf("restore under the running server = %v, want ErrInUse", err)
	}
	s.stop()
	for _, marketData := range []bool{true, false} {
		t.Run(fmt.Sprintf("market data %v", marketData), func(t *testing.T) {
			archive := filepath.Join(dir, fmt.Sprintf("market-%v.tar.gz", marketData))
			m, err := Backup(t.Context(), cfg(source).Config, "test", archive, marketData)
			if err != nil {
				t.Fatal(err)
			}
			if m.MarketData != marketData || m.Schema == 0 {
				t.Errorf("manifest %+v", m)
			}
			want := contents(t, db, tables)
			if !marketData {
				for _, table := range backup.MarketTables {
					want[table] = nil
				}
			}
			restore := func(t *testing.T) map[string]any {
				t.Helper()
				target := newDatabase(t)
				if _, err := Restore(t.Context(), cfg(target).Config, archive, false); err != nil {
					t.Fatal(err)
				}
				return target
			}
			target := restore(t)
			tdb := open(t, target)
			got := contents(t, tdb, tables)
			_ = tdb.Close() // an open connection is what a restore takes for a server
			for _, table := range slices.Sorted(maps.Keys(want)) {
				if !slices.Equal(got[table], want[table]) {
					t.Errorf("%s: %d rows restored, want the %d backed up:\n got %q\nwant %q", table, len(got[table]), len(want[table]), got[table], want[table])
				}
			}
			if len(got) != len(want) {
				t.Errorf("restored tables %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
			}

			if _, err := Restore(t.Context(), cfg(target).Config, archive, false); !errors.Is(err, backup.ErrNotEmpty) {
				t.Errorf("restore over the restored database = %v, want ErrNotEmpty", err)
			}
			base, _, _ := runServer(t, settings(target))
			root := server{base: base}.signIn(t, "root", adminPassword)
			var chans struct {
				Items []struct {
					Secrets []string `json:"secrets"`
				} `json:"items"`
			}
			root.must(http.StatusOK, http.MethodGet, "/api/v1/notification-channels", nil, &chans)
			if len(chans.Items) != 1 || !slices.Equal(chans.Items[0].Secrets, []string{"token"}) {
				t.Errorf("restored channels %+v, want the one with its secret", chans.Items)
			}
			bot := server{base: base}.client(t)
			bot.bearer = tok.Secret
			bot.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, nil)
		})
	}

	// The contract needs empty stores: these are restored from a backup of a
	// new database, as every table is dropped, made and loaded again.
	empty := newDatabase(t)
	st, _, closeStore, err = openDatabase(t.Context(), cfg(empty).Config, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(migrate(t.Context(), st, true), closeStore()); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "empty.tar.gz")
	if _, err := Backup(t.Context(), cfg(empty).Config, "test", archive, true); err != nil {
		t.Fatal(err)
	}
	runStoreContract(t, func(t *testing.T) store {
		t.Helper()
		target := cfg(newDatabase(t)).Config
		if _, err := Restore(t.Context(), target, archive, false); err != nil {
			t.Fatal(err)
		}
		st, _, closeStore, err := openDatabase(t.Context(), target, clock.System{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = closeStore() })
		return st
	})
}

func count(t *testing.T, db *sql.DB, table string) (n int) {
	t.Helper()
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// contents reads every row of every table but goose's, each as text, in order.
func contents(t *testing.T, db *sql.DB, tables string) map[string][]string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), tables)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != "goose_db_version" {
			names = append(names, n)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, n := range names {
		out[n] = rowsOf(t, db, n)
	}
	return out
}

// rowsOf reads every row of table as text, sorted.
func rowsOf(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rs, err := db.QueryContext(t.Context(), "SELECT * FROM "+table) //nolint:gosec // G202: a table name the database listed
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	cols, _ := rs.Columns()
	var lines []string
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprintf("%v", v)
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	return lines
}

func TestRestoreDrillOnSQLite(t *testing.T) {
	runRestoreDrill(t, func(t *testing.T) map[string]any {
		return map[string]any{"dataDir": t.TempDir()}
	}, func(t *testing.T, set map[string]any) *sql.DB {
		db, err := sql.Open("sqlite", filepath.Join(set["dataDir"].(string), "wickframe.db")+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
}

// runStoreContract runs the store contract on the stores newStore returns.
func runStoreContract(t *testing.T, newStore func(t *testing.T) store) {
	t.Run("candles", func(t *testing.T) {
		storetest.TestCandles(t, func(t *testing.T) marketdata.CandleRepository { return newStore(t) })
	})
	t.Run("instruments", func(t *testing.T) {
		storetest.TestInstruments(t, func(t *testing.T) marketdata.InstrumentRepository { return newStore(t) })
	})
	t.Run("sources", func(t *testing.T) {
		storetest.TestSources(t, func(t *testing.T) marketdata.SourceRepository { return newStore(t) })
	})
	t.Run("layouts", func(t *testing.T) {
		storetest.TestLayouts(t, func(t *testing.T) workspace.Repository { return newStore(t) })
	})
	t.Run("drawings", func(t *testing.T) {
		storetest.TestDrawings(t, func(t *testing.T) workspace.Repository { return newStore(t) })
	})
	t.Run("watchlists", func(t *testing.T) {
		storetest.TestWatchlists(t, func(t *testing.T) workspace.Repository { return newStore(t) })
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
	t.Run("audit", func(t *testing.T) {
		storetest.TestAudit(t, func(t *testing.T) audit.Repository { return newStore(t) })
	})
	t.Run("alerts", func(t *testing.T) {
		storetest.TestAlerts(t, func(t *testing.T) alert.Repository { return newStore(t) })
	})
	t.Run("channels", func(t *testing.T) {
		storetest.TestChannels(t, func(t *testing.T) storetest.OutboxStore { return newStore(t) })
	})
	t.Run("outbox", func(t *testing.T) {
		storetest.TestOutbox(t, func(t *testing.T) storetest.OutboxStore { return newStore(t) })
	})
}
