// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

// Errors of a SourceRepository.
var (
	ErrSlugTaken       = errors.New("slug already used")
	ErrSlugConnector   = errors.New("slug used by another connector")
	ErrVersionMismatch = errors.New("version mismatch")
)

// Source is a configured connection to a connector (03 §2.1).
type Source struct {
	ID        id.ID
	Connector string // the connector type, such as binance
	Name      string
	// Slug is the part of an instrument key before the colon. It never
	// changes, as instrument keys in layouts, drawings and watchlists hold it.
	Slug     string
	Settings []byte // a JSON object of the connector's settings
	// Credentials are the connector's secret settings as a JSON object,
	// sealed with the secret package for this row (11 §5), or "" for none.
	Credentials string
	Enabled     bool
	Version     int32
	CreatedAt   int64 // Unix ms UTC
	UpdatedAt   int64
}

// SourceRepository stores data sources.
type SourceRepository interface {
	// Sources returns every source, by slug.
	Sources(ctx context.Context) ([]Source, error)
	// Source returns one, or ErrNotFound.
	Source(ctx context.Context, source id.ID) (Source, error)
	// CreateSource stores a new source. It returns ErrSlugTaken, or
	// ErrSlugConnector if a source of another connector ever had the slug.
	CreateSource(ctx context.Context, s Source) error
	// UpdateSource stores s, all but its slug and creation time, if expected
	// is its stored version. It returns ErrNotFound or ErrVersionMismatch.
	UpdateSource(ctx context.Context, s Source, expected int32) error
	// DeleteSource deletes a source, or returns ErrNotFound.
	DeleteSource(ctx context.Context, source id.ID) error
}

// CredentialsBinding is what a source's sealed credentials are bound to.
func CredentialsBinding(source id.ID) secret.Binding {
	return secret.Binding{Table: "data_sources", Column: "credentials", RowID: source.String()}
}

// ConnectorType is a kind of connector a source can use.
type ConnectorType struct {
	Info     ConnectorInfo // its ID is what a source's Connector holds
	Settings []Setting
	// New returns a connector with the settings and secrets, which Check has
	// passed.
	New func(settings, secrets map[string]string) (Connector, error)
}

// Setting is a text setting of a connector. A secret one is kept in a
// source's sealed credentials, never in its settings.
type Setting struct {
	ID       string
	Title    string
	Secret   bool
	Required bool
	Options  []string // the values it takes, the default first; any text when empty
}

// Schema returns the JSON Schema of the type's settings, secret ones
// included, marked writeOnly.
func (t ConnectorType) Schema() map[string]any {
	props, required := map[string]any{}, []string{}
	for _, s := range t.Settings {
		p := map[string]any{"type": "string", "title": s.Title}
		if s.Secret {
			p["writeOnly"] = true
		}
		if len(s.Options) > 0 {
			p["enum"] = s.Options
		}
		props[s.ID] = p
		if s.Required {
			required = append(required, s.ID)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

// Check returns an error unless settings and secrets hold only the type's
// settings, each in its place, and every required one.
func (t ConnectorType) Check(settings, secrets map[string]string) error {
	known := make(map[string]bool, len(t.Settings))
	for _, s := range t.Settings {
		known[s.ID] = true
		in, other := settings, secrets
		if s.Secret {
			in, other = secrets, settings
		}
		if _, ok := other[s.ID]; ok {
			return fmt.Errorf("setting %s is in the wrong place", s.ID)
		}
		if s.Required && in[s.ID] == "" {
			return fmt.Errorf("setting %s is required", s.ID)
		}
	}
	for _, m := range []map[string]string{settings, secrets} {
		for id := range m {
			if !known[id] {
				return fmt.Errorf("%s has no setting %s", t.Info.Name, id)
			}
		}
	}
	return nil
}
