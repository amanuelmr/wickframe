// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// TestSources runs the SourceRepository contract. newRepo must return an
// empty, migrated store each time it is called.
func TestSources(t *testing.T, newRepo func(t *testing.T) marketdata.SourceRepository) {
	n := int64(10)
	next := func(connector, slug string) marketdata.Source {
		n++
		return marketdata.Source{
			ID: id.New(time.UnixMilli(T0 + n)), Connector: connector, Name: "My " + connector, Slug: slug,
			Settings: []byte(`{}`), Enabled: true, Version: 1, CreatedAt: T0, UpdatedAt: T0,
		}
	}
	create := func(t *testing.T, repo marketdata.SourceRepository, ss ...marketdata.Source) {
		t.Helper()
		for _, s := range ss {
			if err := repo.CreateSource(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(t *testing.T, repo marketdata.SourceRepository, s id.ID) marketdata.Source {
		t.Helper()
		got, err := repo.Source(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Settings are compared as JSON, as Postgres stores them parsed.
	settings := cmp.Transformer("settings", func(b []byte) any {
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return string(b)
		}
		return v
	})

	t.Run("round trips every field and lists by slug", func(t *testing.T) {
		repo := newRepo(t)
		full := next("coinbase", "coinbase-2")
		full.Settings, full.Credentials, full.Enabled = []byte(`{"region": "eu", "depth": 2}`), "v1:abcd1234:nonce:ct", false
		plain := next("binance", "binance")
		create(t, repo, full, plain)
		got, err := repo.Sources(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]marketdata.Source{plain, full}, got, settings); diff != "" {
			t.Errorf("sources differ (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(full, read(t, repo, full.ID), settings); diff != "" {
			t.Errorf("source differs (-want +got):\n%s", diff)
		}
	})

	t.Run("refuses a slug in use", func(t *testing.T) {
		repo := newRepo(t)
		create(t, repo, next("kraken", "kraken"))
		if err := repo.CreateSource(t.Context(), next("kraken", "kraken")); !errors.Is(err, marketdata.ErrSlugTaken) {
			t.Fatalf("CreateSource with a slug in use = %v, want ErrSlugTaken", err)
		}
	})

	t.Run("gives a deleted source's slug only to its connector", func(t *testing.T) {
		repo := newRepo(t)
		old := next("kraken", "kraken")
		create(t, repo, old)
		if err := repo.DeleteSource(t.Context(), old.ID); err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateSource(t.Context(), next("binance", "kraken")); !errors.Is(err, marketdata.ErrSlugConnector) {
			t.Fatalf("CreateSource of another connector with a deleted slug = %v, want ErrSlugConnector", err)
		}
		create(t, repo, next("kraken", "kraken"))
	})

	t.Run("updates all but the slug, connector and creation time, at the expected version", func(t *testing.T) {
		repo := newRepo(t)
		s := next("binance", "binance")
		create(t, repo, s)
		changed := s
		changed.Connector, changed.Slug, changed.CreatedAt = "kraken", "other", T0+5
		changed.Name, changed.Settings, changed.Credentials, changed.Enabled = "Renamed", []byte(`{"a":1}`), "v1:x:y:z", false
		changed.Version, changed.UpdatedAt = 2, T0+9
		if err := repo.UpdateSource(t.Context(), changed, 1); err != nil {
			t.Fatal(err)
		}
		want := changed
		want.Connector, want.Slug, want.CreatedAt = s.Connector, s.Slug, s.CreatedAt
		if diff := cmp.Diff(want, read(t, repo, s.ID), settings); diff != "" {
			t.Errorf("updated source differs (-want +got):\n%s", diff)
		}
		changed.Credentials = ""
		if err := repo.UpdateSource(t.Context(), changed, 1); !errors.Is(err, marketdata.ErrVersionMismatch) {
			t.Fatalf("UpdateSource at a stale version = %v, want ErrVersionMismatch", err)
		}
		changed.Version = 3
		if err := repo.UpdateSource(t.Context(), changed, 2); err != nil {
			t.Fatal(err)
		}
		if got := read(t, repo, s.ID).Credentials; got != "" {
			t.Errorf("credentials after clearing them = %q, want none", got)
		}
		if err := repo.UpdateSource(t.Context(), next("binance", "x"), 1); !errors.Is(err, marketdata.ErrNotFound) {
			t.Fatalf("UpdateSource of an unknown source = %v, want ErrNotFound", err)
		}
	})

	t.Run("deletes a source", func(t *testing.T) {
		repo := newRepo(t)
		s := next("binance", "binance")
		create(t, repo, s)
		if err := repo.DeleteSource(t.Context(), s.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Source(t.Context(), s.ID); !errors.Is(err, marketdata.ErrNotFound) {
			t.Fatalf("Source after DeleteSource = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteSource(t.Context(), s.ID); !errors.Is(err, marketdata.ErrNotFound) {
			t.Fatalf("DeleteSource of a deleted source = %v, want ErrNotFound", err)
		}
	})

	t.Run("stores credentials that open only for their own row", func(t *testing.T) {
		repo := newRepo(t)
		keys, err := secret.NewKeyring(secret.GenerateKey())
		if err != nil {
			t.Fatal(err)
		}
		a, b := next("coinbase", "coinbase"), next("coinbase", "coinbase-2")
		a.Credentials = keys.Seal([]byte(`{"apiKey":"abcd1234"}`), marketdata.CredentialsBinding(a.ID))
		create(t, repo, a, b)
		b.Credentials, b.Version = read(t, repo, a.ID).Credentials, 2
		if err := repo.UpdateSource(t.Context(), b, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := keys.Open(read(t, repo, a.ID).Credentials, marketdata.CredentialsBinding(a.ID)); err != nil {
			t.Fatalf("a's credentials do not open for a: %v", err)
		}
		if _, err := keys.Open(read(t, repo, b.ID).Credentials, marketdata.CredentialsBinding(b.ID)); !errors.Is(err, secret.ErrInvalid) {
			t.Fatalf("a's credentials copied onto b opened for b: %v, want ErrInvalid", err)
		}
	})
}
