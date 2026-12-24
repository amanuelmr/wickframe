// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"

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
