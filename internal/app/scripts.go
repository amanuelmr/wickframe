// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"strconv"
	"sync"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
	"github.com/amanuelmr/wickframe/internal/script/worker"
)

// newPool returns the pool of script workers, each this binary run with
// worker.Command.
func newPool(ctx context.Context, c config.Scripts, log *slog.Logger) (*worker.Pool, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err //nolint:wrapcheck // says what failed
	}
	n := func(v string) uint64 { i, _ := strconv.ParseUint(v, 10, 64); return i }                                                          // config validated them
	limits := scriptrt.Limits{StepsPerBar: n(c.StepsPerBar), StepsPerHistory: n(c.StepsPerHistory), StateValues: int(n(c.MaxStateValues))} //nolint:gosec // as above
	return worker.NewPool(func() *exec.Cmd {
		return exec.CommandContext(ctx, exe, worker.Command, c.WorkerMemoryMB) //nolint:gosec // this binary
	}, limits, log), nil
}

// catalog is the indicators the cache computes: the built-ins, which anyone
// may use, and each user's own scripts, which run in the user's worker. The
// alert engine acts for no user, so it uses no script.
type catalog struct {
	scripts *script.Service
	pool    *worker.Pool
	log     *slog.Logger

	mu sync.Mutex
	// newest holds the newest version of each script looked up, which its
	// series' instances run.
	newest map[id.ID]script.Script
}

func (c *catalog) Lookup(ctx context.Context, ind string) (indicator.Descriptor, bool) {
	sid, ok := script.ParseID(ind)
	if !ok {
		return indicator.Builtins.Lookup(ind)
	}
	sc, err := c.scripts.Get(ctx, httpapi.User(ctx), sid)
	if err != nil {
		if !errors.Is(err, script.ErrNotFound) {
			c.log.ErrorContext(ctx, "look up a script", "script", sid, "error", err)
		}
		return indicator.Descriptor{}, false
	}
	c.mu.Lock()
	if old, ok := c.newest[sid]; !ok || old.Version <= sc.Version {
		c.newest[sid] = sc
	}
	c.mu.Unlock()
	return sc.Descriptor(), true
}

func (c *catalog) New(d indicator.Descriptor, p indicator.Params) (indicator.Indicator, error) {
	sid, ok := script.ParseID(d.ID)
	if !ok {
		return indicator.Builtins.New(d.ID, p) //nolint:wrapcheck // the cache names the series
	}
	c.mu.Lock()
	sc, ok := c.newest[sid]
	c.mu.Unlock()
	// A series of a version since changed or stopped shows nothing.
	if !ok || int(sc.Version) != d.Version || sc.Disabled != "" {
		return stopped{}, nil
	}
	key := d.ID + "@" + strconv.Itoa(d.Version)
	return c.pool.New(sc.Owner, key, sc.Source, p, func(reason string) { //nolint:wrapcheck // as above
		c.mu.Lock()
		if cur := c.newest[sid]; cur.Version == sc.Version {
			cur.Disabled = reason
			c.newest[sid] = cur
		}
		c.mu.Unlock()
		c.scripts.Disable(context.Background(), sid, sc.Version, reason)
	})
}

// stopped is a script that does not run: its outputs are NaN.
type stopped struct{}

var nan = indicator.Output{math.NaN(), math.NaN(), math.NaN(), math.NaN(), math.NaN()}

func (stopped) Update(marketdata.Candle) indicator.Output { return nan }
func (stopped) Close(marketdata.Candle) indicator.Output  { return nan }
func (stopped) WarmUp() int                               { return 0 }
func (stopped) Snapshot() indicator.State                 { return nil }
func (stopped) Restore(indicator.State) error             { return nil }
