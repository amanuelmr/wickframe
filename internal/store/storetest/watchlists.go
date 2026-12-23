// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// TestWatchlists runs the WatchlistRepository contract. newRepo must return an
// empty, migrated store each time it is called.
func TestWatchlists(t *testing.T, newRepo func(t *testing.T) workspace.Repository) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0+1))
	n := int64(10)
	next := func(name string, sections ...workspace.Section) workspace.Watchlist {
		n++
		if len(sections) == 0 {
			sections = []workspace.Section{{Items: []string{}}}
		}
		return workspace.Watchlist{ID: id.New(time.UnixMilli(T0 + n)), Name: name, Sections: sections, Version: 1, CreatedAt: T0, UpdatedAt: T0}
	}
	create := func(t *testing.T, repo workspace.Repository, who id.ID, ws ...workspace.Watchlist) {
		t.Helper()
		for _, w := range ws {
			if err := repo.CreateWatchlist(t.Context(), who, w); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(t *testing.T, repo workspace.Repository, w id.ID) workspace.Watchlist {
		t.Helper()
		got, err := repo.Watchlist(t.Context(), owner, w)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	sections := []workspace.Section{
		{Items: []string{"binance:BTCUSDT", "binance:ETHUSDT"}},
		{Name: "Empty", Items: []string{}},
		{Name: "Majors", Items: []string{"kraken:XBT/USD", "binance:BTCUSDT"}},
	}

	t.Run("round trips the sections in order, empty ones included", func(t *testing.T) {
		repo := newRepo(t)
		w := next("Crypto", sections...)
		create(t, repo, owner, w)
		if diff := cmp.Diff(w, read(t, repo, w.ID)); diff != "" {
			t.Errorf("watchlist (-want +got):\n%s", diff)
		}
	})

	t.Run("lists by name, counting instruments, after a name key", func(t *testing.T) {
		repo := newRepo(t)
		create(t, repo, owner, next("b", sections...), next("A"), next("c"))
		create(t, repo, stranger, next("d"))
		ws, err := repo.Watchlists(t.Context(), owner, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		got, items := make([]string, len(ws)), make([]int, len(ws))
		for i, w := range ws {
			got[i], items[i] = w.Name, w.Items
		}
		if diff := cmp.Diff([]string{"A", "b", "c"}, got); diff != "" {
			t.Errorf("names (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]int{0, 4, 0}, items); diff != "" {
			t.Errorf("items (-want +got):\n%s", diff)
		}
		ws, err = repo.Watchlists(t.Context(), owner, "a", 1)
		if err != nil || len(ws) != 1 || ws[0].Name != "b" {
			t.Errorf("after a, limit 1 = %v, %v, want b", ws, err)
		}
	})

	t.Run("refuses a name used whatever its case and an ID used", func(t *testing.T) {
		repo := newRepo(t)
		w := next("Crypto")
		create(t, repo, owner, w)
		if err := repo.CreateWatchlist(t.Context(), owner, next("CRYPTO")); !errors.Is(err, workspace.ErrNameTaken) {
			t.Errorf("same name = %v, want ErrNameTaken", err)
		}
		again := w
		again.Name = "Other"
		if err := repo.CreateWatchlist(t.Context(), owner, again); !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Errorf("same ID = %v, want ErrVersionMismatch", err)
		}
		create(t, repo, stranger, next("crypto"))
	})

	t.Run("updates the name and sections on the expected version only", func(t *testing.T) {
		repo := newRepo(t)
		w, other := next("Crypto", sections...), next("Other")
		create(t, repo, owner, w, other)
		w.Name, w.Version, w.Sections = "Coins", 2, []workspace.Section{{Items: []string{"binance:SOLUSDT"}}}
		if err := repo.UpdateWatchlist(t.Context(), owner, w, 1); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(w, read(t, repo, w.ID)); diff != "" {
			t.Errorf("updated (-want +got):\n%s", diff)
		}
		if err := repo.UpdateWatchlist(t.Context(), owner, w, 1); !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Errorf("stale = %v, want ErrVersionMismatch", err)
		}
		w.Name, w.Version = "OTHER", 3
		if err := repo.UpdateWatchlist(t.Context(), owner, w, 2); !errors.Is(err, workspace.ErrNameTaken) {
			t.Errorf("used name = %v, want ErrNameTaken", err)
		}
		if err := repo.UpdateWatchlist(t.Context(), stranger, w, 2); !errors.Is(err, workspace.ErrVersionMismatch) {
			t.Errorf("another owner's = %v, want ErrVersionMismatch", err)
		}
	})

	t.Run("deletes a watchlist and its items, the owner's only", func(t *testing.T) {
		repo := newRepo(t)
		w := next("Crypto", sections...)
		create(t, repo, owner, w)
		if err := repo.DeleteWatchlist(t.Context(), stranger, w.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("another owner's = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteWatchlist(t.Context(), owner, w.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Watchlist(t.Context(), owner, w.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("read deleted = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteWatchlist(t.Context(), owner, w.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("delete again = %v, want ErrNotFound", err)
		}
		// Its rows went too: a new watchlist with its ID starts empty.
		w.Sections = []workspace.Section{{Items: []string{}}}
		create(t, repo, owner, w)
		if diff := cmp.Diff(w, read(t, repo, w.ID)); diff != "" {
			t.Errorf("recreated (-want +got):\n%s", diff)
		}
	})
}
