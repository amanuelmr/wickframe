// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/alpaca"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/binance"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/bybit"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/coinbase"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/kraken"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/oanda"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/okx"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// catalogueRefresh is how often catalogues are synced again; each wait adds
// up to an hour of jitter, so installations do not all ask at once.
const catalogueRefresh = 24 * time.Hour

func connectorTypes(clk clock.Clock, limiters *marketdata.HostLimiters) []marketdata.ConnectorType {
	plain := func(c func() marketdata.Connector) marketdata.ConnectorType {
		return marketdata.ConnectorType{Info: c().Info(), New: func(_, _ map[string]string) (marketdata.Connector, error) { return c(), nil }}
	}
	return []marketdata.ConnectorType{
		{
			Info: fake.New(fake.Demo(), clk).Info(), Settings: fake.Settings,
			New: func(settings, _ map[string]string) (marketdata.Connector, error) {
				sc, err := fake.WithSettings(fake.Demo(), settings)
				if err != nil {
					return nil, fmt.Errorf("fake: %w", err)
				}
				return fake.New(sc, clk), nil
			},
		},
		plain(func() marketdata.Connector { return binance.New(binance.Options{Clock: clk, Limiters: limiters}) }),
		plain(func() marketdata.Connector { return kraken.New(kraken.Options{Clock: clk, Limiters: limiters}) }),
		plain(func() marketdata.Connector { return coinbase.New(coinbase.Options{Clock: clk, Limiters: limiters}) }),
		plain(func() marketdata.Connector { return okx.New(okx.Options{Clock: clk, Limiters: limiters}) }),
		{
			Info: alpaca.New(alpaca.Options{}).Info(), Settings: alpaca.Settings,
			New: func(settings, secrets map[string]string) (marketdata.Connector, error) {
				o, err := alpaca.FromSettings(settings, secrets)
				if err != nil {
					return nil, fmt.Errorf("alpaca: %w", err)
				}
				o.Clock, o.Limiters = clk, limiters
				return alpaca.New(o), nil
			},
		},
		{
			Info: oanda.New(oanda.Options{}).Info(), Settings: oanda.Settings,
			New: func(settings, secrets map[string]string) (marketdata.Connector, error) {
				o, err := oanda.FromSettings(settings, secrets)
				if err != nil {
					return nil, fmt.Errorf("oanda: %w", err)
				}
				o.Clock, o.Limiters = clk, limiters
				return oanda.New(o), nil
			},
		},
		{
			Info: bybit.New(bybit.Options{}).Info(), Settings: bybit.Settings,
			New: func(settings, _ map[string]string) (marketdata.Connector, error) {
				o, err := bybit.FromSettings(settings)
				if err != nil {
					return nil, fmt.Errorf("bybit: %w", err)
				}
				o.Clock, o.Limiters = clk, limiters
				return bybit.New(o), nil
			},
		},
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
