// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// keyed is a connector type with a required secret API key and a setting.
var keyed = marketdata.ConnectorType{
	Info:     marketdata.ConnectorInfo{ID: "keyed", Name: "Keyed"},
	Settings: []marketdata.Setting{{ID: "region", Title: "Region"}, {ID: "apiKey", Title: "API key", Secret: true, Required: true}},
	New: func(_, _ map[string]string) (marketdata.Connector, error) {
		return &streamStub{stubConnector: stubConnector{instruments: []marketdata.Instrument{instA}}}, nil
	},
}

type services struct {
	*marketdata.SourceService
	repo marketdata.SourceRepository
	keys *secret.Keyring
	logs *bytes.Buffer
}

// newServices returns a SourceService over a new store.
func newServices(t *testing.T) services {
	t.Helper()
	store := newMemStore()
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	var svc *marketdata.SourceService
	reg := marketdata.NewRegistry(t.Context(), func(s marketdata.Source) (marketdata.Connector, error) { return svc.Build(s) },
		store, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, log)
	svc = marketdata.NewSourceService(store, keys, []marketdata.ConnectorType{keyed}, reg, clock.System{}, log)
	return services{svc, store, keys, &logs}
}

func TestSourceServiceStartsEachSourceItCanAndKeepsTheErrorOfEachItCannot(t *testing.T) {
	s := newServices(t)
	other, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	row := func(slug, connector, settings string, secrets string, keys *secret.Keyring) marketdata.Source {
		t.Helper()
		src := marketdata.Source{
			ID: id.New(time.Now()), Connector: connector, Name: slug, Slug: slug, Settings: []byte(settings),
			Enabled: true, Version: 1,
		}
		if secrets != "" {
			src.Credentials = keys.Seal([]byte(secrets), marketdata.CredentialsBinding(src.ID))
		}
		if err := s.repo.CreateSource(t.Context(), src); err != nil {
			t.Fatal(err)
		}
		return src
	}
	good := row("good", "keyed", `{}`, `{"apiKey":"k"}`, s.keys)
	row("gone", "nyse", `{}`, "", nil)
	unschema := row("unschema", "keyed", `{"colour":"red"}`, `{"apiKey":"k"}`, s.keys)
	row("rekeyed", "keyed", `{}`, `{"apiKey":"k"}`, other)
	if err := s.Start(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	for slug, want := range map[string]string{
		"gone":     `connector "nyse" is not available`,
		"unschema": "settings: Keyed has no setting colour",
		"rekeyed":  "the credentials cannot be opened",
	} {
		if got := s.Status(slug); got.State != marketdata.SourceFailed || !strings.Contains(got.LastError, want) {
			t.Errorf("%s: %+v, want an error with %q", slug, got, want)
		}
	}
	if got := s.Status("good").State; got != marketdata.SourceConnected {
		t.Errorf("good: %s, want connected beside the broken ones", got)
	}
	// The running connector's metadata, which its settings may shape, else the type's.
	if info, _ := s.Info(good); info.ID != "stub" {
		t.Errorf("good's metadata is %q's, want its running connector's", info.ID)
	}
	if info, _ := s.Info(unschema); info.ID != "keyed" {
		t.Errorf("unschema's metadata is %q's, want its type's", info.ID)
	}
}

func TestSourceServiceSeedsOnlyAnEmptyStore(t *testing.T) {
	s := newServices(t)
	keyless := marketdata.ConnectorType{Info: marketdata.ConnectorInfo{ID: "stub", Name: "Stub"}, New: keyed.New}
	var svc *marketdata.SourceService
	reg := marketdata.NewRegistry(t.Context(), func(src marketdata.Source) (marketdata.Connector, error) { return svc.Build(src) },
		newMemStore(), sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, slog.New(slog.NewTextHandler(s.logs, nil)))
	svc = marketdata.NewSourceService(s.repo, s.keys, []marketdata.ConnectorType{keyless}, reg, clock.System{}, slog.New(slog.NewTextHandler(s.logs, nil)))

	if err := svc.Start(t.Context(), []string{"stub", "nyse"}, true); err == nil {
		t.Fatal("Start seeded an unknown connector")
	}
	if all, _ := svc.Sources(t.Context()); len(all) != 0 {
		t.Fatalf("a refused seed stored %d sources, want none", len(all))
	}
	if err := svc.Start(t.Context(), []string{"stub"}, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(t.Context(), []string{"stub", "other"}, true); err != nil {
		t.Fatal(err)
	}
	all, err := svc.Sources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Slug != "stub" || all[0].Name != "Stub" || !all[0].Enabled {
		t.Errorf("sources = %+v, want only the seeded stub", all)
	}
	if !strings.Contains(s.logs.String(), "--sources is ignored") {
		t.Errorf("no warning that --sources is ignored once sources are stored:\n%s", s.logs)
	}
}

func TestSourceServiceKeepsTheSecretsAnUpdateLeavesOut(t *testing.T) {
	s := newServices(t)
	in := marketdata.SourceInput{Connector: "keyed", Name: "Mine", Secrets: map[string]string{"apiKey": "abcdefgh12345678"}, Enabled: true}
	src, err := s.Create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Hints(src); !cmp.Equal(got, map[string]string{"apiKey": "5678"}) {
		t.Errorf("hints = %v, want the key's last 4", got)
	}
	if strings.Contains(src.Credentials, "abcdefgh") || strings.Contains(string(src.Settings), "abcdefgh") {
		t.Errorf("the API key is stored in plain text: %q %s", src.Credentials, src.Settings)
	}
	sealed := src.Credentials
	in.Slug, in.Name, in.Secrets, in.Settings = src.Slug, "Renamed", nil, map[string]string{"region": "eu"}
	if src, err = s.Update(t.Context(), src.ID, 1, in); err != nil {
		t.Fatal(err)
	}
	if got := s.Hints(src); !cmp.Equal(got, map[string]string{"apiKey": "5678"}) || src.Credentials != sealed {
		t.Errorf("hints after an update without secrets = %v, sealed again: %v; want the key kept as sealed", got, src.Credentials != sealed)
	}
	in.Secrets = map[string]string{"apiKey": ""}
	if _, err := s.Update(t.Context(), src.ID, 2, in); !errors.Is(err, marketdata.ErrInvalidSource) {
		t.Errorf("Update removing a required secret = %v, want ErrInvalidSource", err)
	}
	if strings.Contains(s.logs.String(), "abcdefgh") {
		t.Errorf("the API key is in the log:\n%s", s.logs)
	}
}

func TestSourceServiceNamesSlugsAfterTheConnectorAndNeverChangesThem(t *testing.T) {
	s := newServices(t)
	in := marketdata.SourceInput{Connector: "keyed", Secrets: map[string]string{"apiKey": "k"}}
	slugs := make([]string, 0, 2)
	for range 2 {
		src, err := s.Create(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		slugs = append(slugs, src.Slug)
	}
	if !cmp.Equal(slugs, []string{"keyed", "keyed-2"}) {
		t.Errorf("slugs = %v, want keyed and keyed-2", slugs)
	}
	for _, in.Slug = range []string{"Bad slug", marketdata.ImportSource} {
		if _, err := s.Create(t.Context(), in); !errors.Is(err, marketdata.ErrInvalidSource) {
			t.Errorf("Create with slug %q = %v, want ErrInvalidSource", in.Slug, err)
		}
	}
	all, err := s.Sources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*marketdata.SourceInput){
		func(in *marketdata.SourceInput) { in.Slug = "other" },
		func(in *marketdata.SourceInput) { in.Connector = "stub" },
	} {
		up := marketdata.SourceInput{Connector: "keyed", Slug: "keyed", Name: "Keyed"}
		change(&up)
		if _, err := s.Update(t.Context(), all[0].ID, 1, up); !errors.Is(err, marketdata.ErrInvalidSource) {
			t.Errorf("Update to %+v = %v, want ErrInvalidSource", up, err)
		}
	}
}

// meeting is a connector whose catalogue is listed only while another
// meeting's is.
type meeting struct {
	*streamStub
	self, other chan struct{}
}

func (m meeting) Instruments(context.Context) ([]marketdata.Instrument, error) {
	close(m.self)
	select {
	case <-m.other:
		return nil, nil
	case <-time.After(time.Second):
		return nil, errors.New("the other source's catalogue is not being synced")
	}
}

func TestSourceServiceStartsTheSourcesTogether(t *testing.T) {
	a, b := make(chan struct{}), make(chan struct{})
	meets := func(id string, self, other chan struct{}) marketdata.ConnectorType {
		return marketdata.ConnectorType{Info: marketdata.ConnectorInfo{ID: id, Name: id}, New: func(_, _ map[string]string) (marketdata.Connector, error) {
			return meeting{&streamStub{stubConnector: stubConnector{native: []marketdata.Timeframe{marketdata.TF1m}}}, self, other}, nil
		}}
	}
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	store, log := newMemStore(), slog.New(slog.DiscardHandler)
	var svc *marketdata.SourceService
	reg := marketdata.NewRegistry(t.Context(), func(s marketdata.Source) (marketdata.Connector, error) { return svc.Build(s) },
		store, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{}, log)
	svc = marketdata.NewSourceService(store, keys, []marketdata.ConnectorType{meets("a", a, b), meets("b", b, a)}, reg, clock.System{}, log)
	if err := svc.Start(t.Context(), []string{"a", "b"}, true); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"a", "b"} {
		if st := svc.Status(slug); st.LastError != "" {
			t.Errorf("status of %s = %+v, want no error", slug, st)
		}
	}
}
