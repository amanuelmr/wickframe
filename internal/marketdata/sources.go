// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// ErrInvalidSource is returned for a source that cannot be stored as given.
var ErrInvalidSource = errors.New("invalid source")

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// SourceInput is a source as a user configures it.
type SourceInput struct {
	Connector string
	Name      string
	Slug      string
	Settings  map[string]string
	// Secrets are the secret settings to set: on an update, one left out
	// keeps its value and one set to "" is removed.
	Secrets map[string]string
	Enabled bool
}

// SourceService configures data sources, which reg runs.
type SourceService struct {
	repo  SourceRepository
	keys  *secret.Keyring
	types map[string]ConnectorType
	reg   *Registry
	clk   clock.Clock
	log   *slog.Logger
}

// NewSourceService returns a SourceService for the connector types.
func NewSourceService(repo SourceRepository, keys *secret.Keyring, types []ConnectorType, reg *Registry, clk clock.Clock, log *slog.Logger) *SourceService {
	byID := make(map[string]ConnectorType, len(types))
	for _, t := range types {
		byID[t.Info.ID] = t
	}
	return &SourceService{repo: repo, keys: keys, types: byID, reg: reg, clk: clk, log: log}
}

// Types returns the connector types, by ID.
func (s *SourceService) Types() []ConnectorType {
	return slices.SortedFunc(maps.Values(s.types), func(a, b ConnectorType) int { return strings.Compare(a.Info.ID, b.Info.ID) })
}

// Sources returns every source, by slug.
func (s *SourceService) Sources(ctx context.Context) ([]Source, error) {
	all, err := s.repo.Sources(ctx)
	if err != nil {
		return nil, fmt.Errorf("sources: %w", err)
	}
	return all, nil
}

// Source returns a source, or ErrNotFound.
func (s *SourceService) Source(ctx context.Context, source id.ID) (Source, error) {
	src, err := s.repo.Source(ctx, source)
	if err != nil {
		return Source{}, fmt.Errorf("source %s: %w", source, err)
	}
	return src, nil
}

// Status returns how a source is doing.
func (s *SourceService) Status(slug string) SourceStatus { return s.reg.Status(slug) }

// Start runs the stored sources. With none stored, it first stores one per
// connector type in seed, named after it; a seed given when sources are
// stored only gets a warning, as the stored ones are the configuration.
func (s *SourceService) Start(ctx context.Context, seed []string, seedGiven bool) error {
	all, err := s.Sources(ctx)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		for _, connector := range seed {
			if _, ok := s.types[connector]; !ok {
				return fmt.Errorf("unknown source %q", connector)
			}
		}
		for _, connector := range seed {
			src, err := s.create(ctx, SourceInput{Connector: connector, Slug: connector, Enabled: true})
			if err != nil {
				return fmt.Errorf("seed source %s: %w", connector, err)
			}
			all = append(all, src)
		}
		s.log.Info("stored the first data sources", "sources", seed)
	} else if seedGiven {
		s.log.Warn("--sources is ignored, as data sources are stored: it only seeds them on the first start")
	}
	var wg sync.WaitGroup
	for _, src := range all {
		wg.Go(func() { s.reg.Apply(src) }) //nolint:contextcheck // a change applies for the server's lifetime, not the caller's
	}
	wg.Wait()
	return nil
}

// Create stores and applies a new source. Without a slug it gets its
// connector's ID, followed by -2, -3 and so on if that is taken.
func (s *SourceService) Create(ctx context.Context, in SourceInput) (Source, error) {
	src, err := s.create(ctx, in)
	if err == nil {
		s.reg.Apply(src) //nolint:contextcheck // a change applies for the server's lifetime, not the caller's
	}
	return src, err
}

// create stores a new source without applying it.
func (s *SourceService) create(ctx context.Context, in SourceInput) (Source, error) {
	t, ok := s.types[in.Connector]
	if !ok {
		return Source{}, fmt.Errorf("%w: unknown connector %q", ErrInvalidSource, in.Connector)
	}
	now := s.clk.Now()
	src := Source{ID: id.New(now), Connector: in.Connector, Name: in.Name, Enabled: in.Enabled, Version: 1, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli()}
	if src.Name == "" {
		src.Name = t.Info.Name
	}
	if err := s.fill(&src, t, in, nil); err != nil {
		return Source{}, err
	}
	for n := 1; ; n++ {
		src.Slug = in.Slug
		switch {
		case src.Slug == "":
			src.Slug = t.Info.ID
			if n > 1 {
				src.Slug += "-" + strconv.Itoa(n)
			}
		case !slugPattern.MatchString(src.Slug):
			return Source{}, fmt.Errorf("%w: slug %q must be a lowercase letter then up to 31 lowercase letters, digits or hyphens", ErrInvalidSource, src.Slug)
		case src.Slug == ImportSource:
			return Source{}, fmt.Errorf("%w: slug %q is kept for imported instruments", ErrInvalidSource, src.Slug)
		}
		err := s.repo.CreateSource(ctx, src)
		if in.Slug == "" && (errors.Is(err, ErrSlugTaken) || errors.Is(err, ErrSlugConnector)) {
			continue
		}
		if err != nil {
			return Source{}, fmt.Errorf("create source: %w", err)
		}
		return src, nil
	}
}

// Update stores and applies a source as in, at the expected version. Its
// connector and slug cannot change.
func (s *SourceService) Update(ctx context.Context, source id.ID, expected int32, in SourceInput) (Source, error) {
	src, err := s.Source(ctx, source)
	if err != nil {
		return Source{}, err
	}
	if src.Version != expected {
		return Source{}, ErrVersionMismatch
	}
	if in.Connector != src.Connector || in.Slug != src.Slug {
		return Source{}, fmt.Errorf("%w: a source's connector and slug cannot change", ErrInvalidSource)
	}
	t, ok := s.types[src.Connector]
	if !ok {
		return Source{}, fmt.Errorf("%w: connector %q is not available", ErrInvalidSource, src.Connector)
	}
	// Credentials that no longer open, as after a key change, are replaced
	// by the ones given.
	old, _ := s.secrets(src)
	src.Name, src.Enabled, src.Version, src.UpdatedAt = in.Name, in.Enabled, expected+1, s.clk.Now().UnixMilli()
	if err := s.fill(&src, t, in, old); err != nil {
		return Source{}, err
	}
	if err := s.repo.UpdateSource(ctx, src, expected); err != nil {
		return Source{}, fmt.Errorf("update source %s: %w", source, err)
	}
	s.reg.Apply(src) //nolint:contextcheck // a change applies for the server's lifetime, not the caller's
	return src, nil
}

// fill sets a source's settings and sealed credentials from in, over the old
// secrets, after checking them against its type.
func (s *SourceService) fill(src *Source, t ConnectorType, in SourceInput, old map[string]string) error {
	if strings.TrimSpace(src.Name) == "" || len(src.Name) > 64 {
		return fmt.Errorf("%w: a name of 1 to 64 characters is required", ErrInvalidSource)
	}
	secrets := maps.Clone(old)
	if secrets == nil {
		secrets = map[string]string{}
	}
	for k, v := range in.Secrets {
		if v == "" {
			delete(secrets, k)
		} else {
			secrets[k] = v
		}
	}
	settings := in.Settings
	if settings == nil {
		settings = map[string]string{}
	}
	if err := t.Check(settings, secrets); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSource, err)
	}
	src.Settings, _ = json.Marshal(settings)
	if old != nil && maps.Equal(secrets, old) {
		return nil // sealing again would change the ciphertext and restart the source
	}
	src.Credentials = ""
	if len(secrets) > 0 {
		plain, _ := json.Marshal(secrets)
		src.Credentials = s.keys.Seal(plain, CredentialsBinding(src.ID))
	}
	return nil
}

// Delete deletes a source and stops it. Its instruments and candles stay.
func (s *SourceService) Delete(ctx context.Context, src Source) error {
	if err := s.repo.DeleteSource(ctx, src.ID); err != nil {
		return fmt.Errorf("delete source %s: %w", src.ID, err)
	}
	s.reg.Remove(src.Slug)
	return nil
}

// Hints returns the last 4 characters of each of a source's secrets that is
// long enough for them not to give it away, and "" for the others.
func (s *SourceService) Hints(src Source) map[string]string {
	secrets, _ := s.secrets(src)
	out := make(map[string]string, len(secrets))
	for k, v := range secrets {
		if len(v) >= 12 {
			out[k] = v[len(v)-4:]
		} else {
			out[k] = ""
		}
	}
	return out
}

// Build returns the connector of a source, or why it cannot run.
func (s *SourceService) Build(src Source) (Connector, error) {
	t, ok := s.types[src.Connector]
	if !ok {
		return nil, fmt.Errorf("connector %q is not available", src.Connector)
	}
	var settings map[string]string
	if err := json.Unmarshal(src.Settings, &settings); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	secrets, err := s.secrets(src)
	if err != nil {
		return nil, err
	}
	if err := t.Check(settings, secrets); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	return t.New(settings, secrets)
}

func (s *SourceService) secrets(src Source) (map[string]string, error) {
	out := map[string]string{}
	if src.Credentials == "" {
		return out, nil
	}
	plain, err := s.keys.Open(src.Credentials, CredentialsBinding(src.ID))
	if err != nil {
		return nil, fmt.Errorf("the credentials cannot be opened, as when the secret key changed: %w", err)
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	return out, nil
}

// Type returns a connector type by ID.
func (s *SourceService) Type(connector string) (ConnectorType, bool) {
	t, ok := s.types[connector]
	return t, ok
}

// Info returns the metadata of a source's running connector, which its
// settings may shape, else of its connector type.
func (s *SourceService) Info(src Source) (ConnectorInfo, bool) {
	if c := s.reg.Connector(src.Slug); c != nil {
		return c.Info(), true
	}
	t, ok := s.types[src.Connector]
	return t.Info, ok
}

// Running returns the slugs of the running sources, sorted.
func (s *SourceService) Running() []string { return s.reg.Slugs() }

// TestResult is what testing a source found.
type TestResult struct {
	Instruments int    // active ones
	Symbol      string // the instrument whose newest bar was read
	CandleT     int64  // that bar's open time
}

// TestError is the step at which testing a source failed: connector,
// instruments or candle.
type TestError struct {
	Step string
	Err  error
}

func (e *TestError) Error() string { return e.Step + ": " + e.Err.Error() }
func (e *TestError) Unwrap() error { return e.Err }

// Test checks that a source works with a connector of its own: it lists the
// active instruments, then reads the newest closed 1m bar of the last two
// hours of one, the first with base BTC if there is one.
func (s *SourceService) Test(ctx context.Context, src Source) (TestResult, error) {
	c, err := s.Build(src)
	if err != nil {
		return TestResult{}, &TestError{"connector", err}
	}
	all, err := c.Instruments(ctx)
	if err != nil {
		return TestResult{}, &TestError{"instruments", err}
	}
	var res TestResult
	btc := false
	for _, in := range all {
		if in.Status != StatusActive {
			continue
		}
		res.Instruments++
		if res.Symbol == "" || in.Base == "BTC" && !btc {
			res.Symbol, btc = in.Symbol, in.Base == "BTC"
		}
	}
	if res.Instruments == 0 {
		return TestResult{}, &TestError{"instruments", errors.New("the source lists no active instrument")}
	}
	now := s.clk.Now().UnixMilli()
	bars, err := Derive(c, s.clk).History(ctx, HistoryRequest{Symbol: res.Symbol, TF: TF1m, From: now - 2*3_600_000, To: now})
	if err == nil && len(bars) == 0 {
		err = fmt.Errorf("no 1m bar of %s in the last two hours", res.Symbol)
	}
	if err != nil {
		return TestResult{}, &TestError{"candle", err}
	}
	res.CandleT = bars[len(bars)-1].T
	return res, nil
}
