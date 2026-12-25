// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package app

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestRestoreDrillOnPostgres(t *testing.T) {
	ctx := context.Background()
	provider, err := testcontainers.NewDockerProvider()
	if err == nil {
		defer func() { _ = provider.Close() }()
		err = provider.Health(ctx)
	}
	if err != nil {
		t.Skipf("Docker is not available, so the PostgreSQL tests are skipped (%v)", err)
	}
	image := cmp.Or(os.Getenv("WICKFRAME_TEST_POSTGRES_IMAGE"), "postgres:18-alpine")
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
	runRestoreDrill(t, func(t *testing.T) map[string]any {
		t.Helper()
		name := fmt.Sprintf("drill_%d", n.Add(1))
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
		return map[string]any{"database.driver": "postgres", "database.postgres.dsn": u.String()}
	}, func(t *testing.T, set map[string]any) *sql.DB {
		db, err := sql.Open("pgx", set["database.postgres.dsn"].(string))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}, "SELECT tablename FROM pg_tables WHERE schemaname = current_schema()")
}
