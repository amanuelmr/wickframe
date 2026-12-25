// SPDX-License-Identifier: AGPL-3.0-only

// Package migrations embeds the goose SQL migrations of both dialects. Every
// migration exists in both directories with the same number and name
// (08-storage §3); they are forward-only, so they have no Down sections.
package migrations

import (
	"embed"
	"io/fs"
	"strconv"
	"strings"

	"github.com/pressly/goose/v3"
)

//go:embed sqlite/*.sql postgres/*.sql
var files embed.FS

// SQLite and Postgres hold each dialect's migrations at their root.
var (
	SQLite   = sub("sqlite")
	Postgres = sub("postgres")
)

func sub(dir string) fs.FS {
	f, err := fs.Sub(files, dir)
	if err != nil {
		panic(err) // dir is a constant that the embed pattern above guarantees
	}
	return f
}

// Newest returns the highest migration number among a dialect's SQL files and
// Go migrations.
func Newest(fsys fs.FS, gos []*goose.Migration) int64 {
	var n int64
	names, _ := fs.Glob(fsys, "*.sql") // the pattern is valid
	for _, name := range names {
		digits, _, _ := strings.Cut(name, "_")
		v, _ := strconv.ParseInt(digits, 10, 64)
		n = max(n, v)
	}
	for _, m := range gos {
		n = max(n, m.Version)
	}
	return n
}
