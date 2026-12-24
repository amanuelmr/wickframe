// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/binance"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/coinbase"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/kraken"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// DefaultSources are the sources enabled unless told otherwise.
var DefaultSources = []string{"fake"}

// catalogueRefresh is how often catalogues are synced again; each wait adds
// up to an hour of jitter, so installations do not all ask at once.
const catalogueRefresh = 24 * time.Hour

func connectorTypes(clk clock.Clock, limiters *marketdata.HostLimiters) []marketdata.ConnectorType {
	plain := func(id, name string, c func() marketdata.Connector) marketdata.ConnectorType {
		return marketdata.ConnectorType{ID: id, Name: name, New: func(_, _ map[string]string) (marketdata.Connector, error) { return c(), nil }}
	}
	return []marketdata.ConnectorType{
		plain("fake", "Fake market", func() marketdata.Connector { return fake.New(fake.Demo(), clk) }),
		plain("binance", "Binance", func() marketdata.Connector { return binance.New(binance.Options{Clock: clk, Limiters: limiters}) }),
		plain("kraken", "Kraken", func() marketdata.Connector { return kraken.New(kraken.Options{Clock: clk, Limiters: limiters}) }),
		plain("coinbase", "Coinbase", func() marketdata.Connector { return coinbase.New(coinbase.Options{Clock: clk, Limiters: limiters}) }),
	}
}

// syncCatalogue syncs a source's catalogue and logs the outcome. A failure
// leaves the stored catalogue in use, so serve starts without the network.
func syncCatalogue(ctx context.Context, repo marketdata.InstrumentRepository, slug string, c marketdata.Connector, log *slog.Logger) {
	diff, err := marketdata.SyncCatalogue(ctx, repo, slug, c)
	if err != nil {
		log.Error("could not sync the instrument catalogue", "source", slug, logx.KeyErr, err)
		return
	}
	log.Info("synced the instrument catalogue", "source", slug, "new", len(diff.New), "delisted", len(diff.Delisted), "changed", len(diff.Changed))
}

func refreshCatalogues(ctx context.Context, repo marketdata.InstrumentRepository, connectors marketdata.Connectors, log *slog.Logger) error {
	for {
		timer := time.NewTimer(catalogueRefresh + rand.N(time.Hour)) //nolint:gosec // jitter, not security
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		for _, slug := range connectors.Slugs() {
			if c := connectors.Connector(slug); c != nil {
				syncCatalogue(ctx, repo, slug, c, log)
			}
		}
	}
}
