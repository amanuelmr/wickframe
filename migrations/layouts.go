// SPDX-License-Identifier: AGPL-3.0-only

package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Go migrations, registered by both stores, so every migration number still
// exists for both dialects.
var (
	SQLiteGo   = []*goose.Migration{layoutsForDrawings(false)}
	PostgresGo = []*goose.Migration{layoutsForDrawings(true)}
)

// layoutsForDrawings is migration 6. It gives each owner with drawings saved
// before layouts existed an "Untitled" default layout holding them all, open
// on the instrument of the one changed last. It is Go because SQL can make no
// UUIDv7 on SQLite or Postgres 16.
func layoutsForDrawings(postgres bool) *goose.Migration {
	q := func(s string) string {
		if !postgres {
			return s
		}
		for i := 1; strings.Contains(s, "?"); i++ {
			s = strings.Replace(s, "?", "$"+strconv.Itoa(i), 1)
		}
		return s
	}
	key := func(v id.ID) any {
		if postgres {
			return v.String()
		}
		return v[:]
	}
	up := func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT owner_id, instrument_key FROM drawings d
			WHERE layout_id IS NULL AND updated_at = (
				SELECT max(updated_at) FROM drawings WHERE owner_id = d.owner_id AND layout_id IS NULL)`)
		if err != nil {
			return fmt.Errorf("drawings without a layout: %w", err)
		}
		defer func() { _ = rows.Close() }()
		type newest struct {
			owner      any
			instrument string
		}
		last := map[string]newest{}
		for rows.Next() {
			var owner any
			var instrument string
			if err := rows.Scan(&owner, &instrument); err != nil {
				return fmt.Errorf("drawings without a layout: %w", err)
			}
			last[fmt.Sprint(owner)] = newest{owner, instrument}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("drawings without a layout: %w", err)
		}
		now := time.Now() //nolint:forbidigo // migrations run before the app and its clock
		isDefault := any(1)
		if postgres {
			isDefault = true
		}
		for _, o := range last {
			// The layout as schema version 1 wrote it, whatever the app writes now.
			instrument, _ := json.Marshal(o.instrument)
			doc := `{"panes":[{"indicators":[],"instrument":` + string(instrument) + `,"tf":"1m","type":"candles","volume":true}]}`
			layout := id.New(now)
			if _, err := tx.ExecContext(ctx, q(`
				INSERT INTO layouts (id, owner_id, name, name_key, doc, schema_version, is_default, version, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`),
				key(layout), o.owner, "Untitled", "untitled", doc, 1, isDefault, now.UnixMilli(), now.UnixMilli(),
			); err != nil {
				return fmt.Errorf("layout for drawings: %w", err)
			}
			if _, err := tx.ExecContext(ctx, q(`UPDATE drawings SET layout_id = ? WHERE owner_id = ? AND layout_id IS NULL`),
				key(layout), o.owner); err != nil {
				return fmt.Errorf("drawings into layout: %w", err)
			}
		}
		return nil
	}
	return goose.NewGoMigration(6, &goose.GoFunc{RunTx: up}, nil)
}
