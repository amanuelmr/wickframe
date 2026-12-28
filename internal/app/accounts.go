// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/password"
)

// Accounts opens the configured database, migrated as serve would, for the
// account commands run on the host, with its audit log, and returns how to
// close it.
func Accounts(ctx context.Context, c config.Config) (*identity.Service, *audit.Service, func() error, error) {
	clk := clock.System{}
	store, _, closeStore, err := openDatabase(ctx, c, clk)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := migrate(ctx, store, c.Database.Migrate); err != nil {
		return nil, nil, nil, errors.Join(err, closeStore())
	}
	ids, err := identity.NewService(store, clk, password.DefaultParams, nil)
	if err != nil {
		return nil, nil, nil, errors.Join(err, closeStore())
	}
	return ids, audit.NewService(store, clk), closeStore, nil
}

// Importer opens the configured database, migrated, for importing candles on
// this host.
func Importer(ctx context.Context, c config.Config) (*marketdata.Importer, func() error, error) {
	clk := clock.System{}
	store, _, closeStore, err := openDatabase(ctx, c, clk)
	if err != nil {
		return nil, nil, err
	}
	if err := migrate(ctx, store, c.Database.Migrate); err != nil {
		return nil, nil, errors.Join(err, closeStore())
	}
	return marketdata.NewImporter(store, store, clk), closeStore, nil
}
