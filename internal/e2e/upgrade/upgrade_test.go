// SPDX-License-Identifier: AGPL-3.0-only

// Package upgrade tests upgrading a database from an earlier release (QS7):
// the earlier binary makes and fills it through its API, then this one
// migrates it and must serve the same data.
package upgrade

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/amanuelmr/wickframe/migrations"
)

const (
	drawingID   = "019b4a6e-0000-7000-8000-0000000000d1"
	watchlistID = "019b4a6e-0000-7000-8000-0000000000e1"
)

func TestUpgradeFromAnEarlierRelease(t *testing.T) {
	from, binary := os.Getenv("WICKFRAME_TEST_UPGRADE_FROM"), os.Getenv("WICKFRAME_TEST_BINARY")
	if from == "" || binary == "" {
		t.Skip("set WICKFRAME_TEST_UPGRADE_FROM to an earlier release's binary and WICKFRAME_TEST_BINARY to this one's")
	}
	t.Run("sqlite", func(t *testing.T) {
		upgrade(t, from, binary, dialect{
			newDatabase: func() database {
				dir := t.TempDir()
				return database{
					args: []string{"--data-dir", dir},
					open: func() (*sql.DB, error) { return sql.Open("sqlite", dir+"/wickframe.db") },
				}
			},
			tables: "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'",
			schema: "SELECT type || ' ' || name || ' ' || coalesce(sql, '') FROM sqlite_schema ORDER BY 1",
			newest: migrations.Newest(migrations.SQLite, migrations.SQLiteGo),
		})
	})
	t.Run("postgres", func(t *testing.T) {
		newDSN := startPostgres(t)
		upgrade(t, from, binary, dialect{
			newDatabase: func() database {
				dsn := newDSN()
				return database{
					args: []string{"--data-dir", t.TempDir()},
					env:  []string{"WICKFRAME_DATABASE_DRIVER=postgres", "WICKFRAME_DATABASE_POSTGRES_DSN=" + dsn},
					open: func() (*sql.DB, error) { return sql.Open("pgx", dsn) },
				}
			},
			tables: "SELECT tablename FROM pg_tables WHERE schemaname = current_schema()",
			schema: `SELECT table_name || '.' || column_name || ' ' || data_type || ' ' || is_nullable || ' ' || coalesce(column_default, '') || ' ' || is_identity
				FROM information_schema.columns WHERE table_schema = current_schema()
				UNION ALL SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema()
				UNION ALL SELECT conrelid::regclass || ' ' || conname || ' ' || pg_get_constraintdef(oid) FROM pg_constraint WHERE connamespace = current_schema()::regnamespace
				ORDER BY 1`,
			newest: migrations.Newest(migrations.Postgres, migrations.PostgresGo),
		})
	})
}

// A database is where a binary keeps its data: its flags, environment, and a
// connection for the test to read it.
type database struct {
	args, env []string
	open      func() (*sql.DB, error)
}

// A dialect makes new databases and lists their tables and their schema, the
// latter as rows of text to compare.
type dialect struct {
	newDatabase    func() database
	tables, schema string
	newest         int64
}

// upgrade fills a new database through the earlier release's API, runs this
// binary on it and checks that it migrated to the schema this binary makes on
// a new database, on which the store contract is run, and kept the data.
func upgrade(t *testing.T, from, binary string, d dialect) {
	db := d.newDatabase()
	args, env, open, tables := db.args, db.env, db.open, d.tables
	old := start(t, from, args, env)
	var layouts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	call(t, old.url, http.MethodGet, "/api/v1/layouts", nil, http.StatusOK, &layouts)
	if len(layouts.Items) == 0 {
		t.Fatal("the earlier release made no layout")
	}
	layout := layouts.Items[0].ID
	call(t, old.url, http.MethodPost, "/api/v1/drawings:batchUpdate", map[string]any{
		"layout": layout, "instrument": "fake:DEMO",
		"upserts": []any{map[string]any{
			"id": drawingID, "tool": "horizontal_line", "anchors": []any{map[string]any{"t": 0, "p": 101.5}},
			"style": map[string]any{"color": "ink", "width": 1, "dash": false}, "v": 1, "z": 0, "locked": false, "hidden": false, "version": 0,
		}},
	}, http.StatusOK, nil)
	call(t, old.url, http.MethodPost, "/api/v1/watchlists", map[string]any{
		"id": watchlistID, "name": "Majors", "sections": []any{map[string]any{"name": "", "items": []string{"fake:DEMO"}}},
	}, http.StatusCreated, nil)
	call(t, old.url, http.MethodPost, "/api/v1/sources", map[string]any{
		"connector": "fake", "name": "Second market", "slug": "second", "settings": map[string]string{}, "credentials": map[string]string{},
	}, http.StatusCreated, nil)
	old.stop(t)
	before := rowCounts(t, open, tables)

	cur := start(t, binary, args, env)
	var drawings struct {
		Items []struct {
			ID      string `json:"id"`
			Anchors []struct {
				P float64 `json:"p"`
			} `json:"anchors"`
		} `json:"items"`
	}
	call(t, cur.url, http.MethodGet, "/api/v1/drawings?layout="+layout+"&instrument=fake:DEMO", nil, http.StatusOK, &drawings)
	if len(drawings.Items) != 1 || drawings.Items[0].ID != drawingID || drawings.Items[0].Anchors[0].P != 101.5 {
		t.Errorf("drawings after the upgrade = %+v, want the one made before", drawings.Items)
	}
	var watchlist struct {
		Name     string `json:"name"`
		Sections []struct {
			Items []string `json:"items"`
		} `json:"sections"`
	}
	call(t, cur.url, http.MethodGet, "/api/v1/watchlists/"+watchlistID, nil, http.StatusOK, &watchlist)
	if watchlist.Name != "Majors" || len(watchlist.Sections) != 1 || len(watchlist.Sections[0].Items) != 1 || watchlist.Sections[0].Items[0] != "fake:DEMO" {
		t.Errorf("watchlist after the upgrade = %+v", watchlist)
	}
	var sources struct {
		Items []struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"items"`
	}
	call(t, cur.url, http.MethodGet, "/api/v1/sources", nil, http.StatusOK, &sources)
	if !strings.Contains(fmt.Sprint(sources.Items), "{second Second market}") {
		t.Errorf("sources after the upgrade = %+v, want the second market", sources.Items)
	}
	cur.stop(t)

	conn, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var version int64
	if err := conn.QueryRowContext(t.Context(), "SELECT max(version_id) FROM goose_db_version").Scan(&version); err != nil || version != d.newest {
		t.Errorf("schema after the upgrade = %d, %v; want %d", version, err, d.newest)
	}
	fresh := d.newDatabase()
	start(t, binary, fresh.args, fresh.env).stop(t)
	if got, want := lines(t, open, d.schema), lines(t, fresh.open, d.schema); !slices.Equal(got, want) {
		t.Errorf("the upgraded schema differs from a new database's:\n got %q\nwant %q", got, want)
	}
	after := rowCounts(t, open, tables)
	for table, n := range before {
		if after[table] < n {
			t.Errorf("%s has %d rows after the upgrade, want at least the %d before", table, after[table], n)
		}
	}
}

type process struct {
	url  string
	cmd  *exec.Cmd
	logs *bytes.Buffer
	done chan struct{} // closed when the output ends, after which logs may be read
}

// start runs binary serve on a free loopback port with the fake source and
// returns once it is ready.
func start(t *testing.T, binary string, args, env []string) process {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"serve", "--sources", "fake", "--addr", "127.0.0.1:0"}, args...)...) //nolint:gosec // G204: the binaries the test was given
	cmd.Env = append(os.Environ(), env...)
	logs := new(bytes.Buffer)
	// Releases have logged to either stream.
	out, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	found, done := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			line := sc.Text()
			logs.WriteString(line + "\n")
			var entry struct {
				Msg string `json:"msg"`
				URL string `json:"url"`
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Msg == "serving" {
				found <- entry.URL
			}
		}
		_, _ = io.Copy(io.Discard, out)
	}()
	p := process{cmd: cmd, logs: logs, done: done}
	select {
	case p.url = <-found:
	case <-done:
		t.Fatalf("%s exited: %v\n%s", binary, cmd.Wait(), logs)
	case <-time.After(30 * time.Second):
		p.kill(t, "did not start")
	}
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, p.url+"/readyz", nil)
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			p.kill(t, "did not get ready")
		}
	}
	return p
}

func (p process) kill(t *testing.T, why string) {
	t.Helper()
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
	<-p.done
	t.Fatalf("%s %s:\n%s", p.cmd.Path, why, p.logs)
}

func (p process) stop(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := p.cmd.Wait()
	<-p.done
	if err != nil {
		t.Fatalf("%s stopped with %v:\n%s", p.cmd.Path, err, p.logs)
	}
}

func call(t *testing.T, base, method, path string, body any, want int, out any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, base+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, res.StatusCode, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s %s: %v in %s", method, path, err, b)
		}
	}
}

// lines runs query, whose rows are one text column each.
func lines(t *testing.T, open func() (*sql.DB, error), query string) []string {
	t.Helper()
	db, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// rowCounts counts the rows of every table but goose's, which tables lists.
func rowCounts(t *testing.T, open func() (*sql.DB, error), tables string) map[string]int {
	t.Helper()
	names := lines(t, open, tables)
	db, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	counts := map[string]int{}
	for _, n := range names {
		if n == "goose_db_version" {
			continue
		}
		var c int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+n).Scan(&c); err != nil { //nolint:gosec // G202: a table name the database listed
			t.Fatal(err)
		}
		counts[n] = c
	}
	return counts
}

// startPostgres starts PostgreSQL and returns a function that makes a new
// database on it and returns its DSN.
func startPostgres(t *testing.T) func() string {
	t.Helper()
	ctx := context.Background()
	provider, err := testcontainers.NewDockerProvider()
	if err == nil {
		defer func() { _ = provider.Close() }()
		err = provider.Health(ctx)
	}
	if err != nil {
		t.Skipf("Docker is not available, so the PostgreSQL upgrade is skipped (%v)", err)
	}
	image := cmp.Or(os.Getenv("WICKFRAME_TEST_POSTGRES_IMAGE"), "postgres:18-alpine")
	ctr, err := tcpostgres.Run(ctx, image, tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	t.Logf("upgrading on %s", image)
	admin, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	return func() string {
		n++
		name := fmt.Sprintf("upgrade_%d", n)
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
