// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"context"
	"testing"
)

// Schema is a store's migrations.
type Schema interface {
	Migrate(ctx context.Context) error
	SchemaVersions(ctx context.Context) (current, newest int64, err error)
}

// TestSchema runs the schema version contract. open must return a fresh,
// unmigrated store.
func TestSchema(t *testing.T, open func(t *testing.T) Schema) {
	s := open(t)
	current, newest, err := s.SchemaVersions(t.Context())
	if err != nil || current != 0 || newest < 8 {
		t.Fatalf("versions of an empty database = %d, %d, %v; want 0 and the newest migration", current, newest, err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now, again, err := s.SchemaVersions(t.Context()); err != nil || now != newest || again != newest {
		t.Errorf("versions after migrating = %d, %d, %v; want both %d", now, again, err, newest)
	}
}
