package postgres

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

const (
	// MaxClientProtocolTemplateRevisions bounds startup memory and compilation
	// work. The extra row requested from PostgreSQL makes truncation explicit.
	MaxClientProtocolTemplateRevisions = 1024
	clientProtocolTemplateReadLimit    = MaxClientProtocolTemplateRevisions + 1
)

type clientProtocolTemplateRevisionQueries interface {
	ListClientProtocolTemplateRevisions(context.Context, postgresdb.ListClientProtocolTemplateRevisionsParams) ([]postgresdb.ListClientProtocolTemplateRevisionsRow, error)
}

// ClientProtocolTemplateRepository is a read-only PostgreSQL adapter for the
// caller-facing Client Template catalog. Provider Template rows are never
// loaded through this repository.
type ClientProtocolTemplateRepository struct {
	queries clientProtocolTemplateRevisionQueries
}

// NewClientProtocolTemplateRepository creates a bounded, read-only runtime
// loader. Drafts are intentionally invisible to this adapter.
func NewClientProtocolTemplateRepository(pool *pgxpool.Pool) (*ClientProtocolTemplateRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return newClientProtocolTemplateRepository(postgresdb.New(pool)), nil
}

func newClientProtocolTemplateRepository(queries clientProtocolTemplateRevisionQueries) *ClientProtocolTemplateRepository {
	return &ClientProtocolTemplateRepository{queries: queries}
}

// LoadCatalog compiles every immutable Published or Retired revision. A
// retired revision remains available for rendering an existing Job, but its
// runtime catalog marks it inactive so new Client Protocol Jobs cannot use it.
func (repository *ClientProtocolTemplateRepository) LoadCatalog(ctx context.Context) (*customin.MemoryCatalog, error) {
	if repository == nil || repository.queries == nil {
		return nil, fmt.Errorf("PostgreSQL Client Protocol Template Repository is not configured")
	}
	if ctx == nil {
		return nil, fmt.Errorf("context is required")
	}
	rows, err := repository.queries.ListClientProtocolTemplateRevisions(ctx, postgresdb.ListClientProtocolTemplateRevisionsParams{
		ReadLimit: clientProtocolTemplateReadLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("list Client Protocol Template revisions: %w", err)
	}
	if len(rows) > MaxClientProtocolTemplateRevisions {
		return nil, fmt.Errorf("Client Protocol Template revision count exceeds maximum %d", MaxClientProtocolTemplateRevisions)
	}
	catalog, err := customin.NewMemoryCatalog()
	if err != nil {
		return nil, fmt.Errorf("build Client Protocol Template catalog: %w", err)
	}
	for index, row := range rows {
		compiled, err := compileClientProtocolTemplateRow(row)
		if err != nil {
			return nil, fmt.Errorf("load Client Protocol Template revision %d (%q): %w", index, row.Revision, err)
		}
		switch row.Status {
		case "PUBLISHED":
			if err := catalog.Register(compiled); err != nil {
				return nil, fmt.Errorf("register Client Protocol Template revision %q: %w", row.Revision, err)
			}
		case "RETIRED":
			if err := catalog.RegisterRetired(compiled); err != nil {
				return nil, fmt.Errorf("register retired Client Protocol Template revision %q: %w", row.Revision, err)
			}
		default:
			return nil, fmt.Errorf("Client Protocol Template revision %q has invalid status %q", row.Revision, row.Status)
		}
	}
	return catalog, nil
}

func compileClientProtocolTemplateRow(row postgresdb.ListClientProtocolTemplateRevisionsRow) (*customin.Template, error) {
	if strings.TrimSpace(row.Revision) == "" || strings.TrimSpace(row.Revision) != row.Revision {
		return nil, fmt.Errorf("revision is blank or not normalized")
	}
	if row.Protocol != customin.Protocol {
		return nil, fmt.Errorf("protocol must be %q", customin.Protocol)
	}
	if row.AdapterRevision != customin.AdapterRevision {
		return nil, fmt.Errorf("adapter revision must be %q", customin.AdapterRevision)
	}
	if row.Status != "PUBLISHED" && row.Status != "RETIRED" {
		return nil, fmt.Errorf("status %q is invalid", row.Status)
	}
	if len(row.ChecksumSha256) != 32 {
		return nil, fmt.Errorf("checksum must contain 32 bytes")
	}
	compiled, err := customin.CompileJSON(row.Definition)
	if err != nil {
		return nil, fmt.Errorf("compile definition: %w", err)
	}
	if compiled.Revision() != row.Revision {
		return nil, fmt.Errorf("definition revision does not match row identity")
	}
	expected, err := compiled.Checksum()
	if err != nil {
		return nil, fmt.Errorf("calculate definition checksum: %w", err)
	}
	if subtle.ConstantTimeCompare(row.ChecksumSha256, expected[:]) != 1 {
		return nil, fmt.Errorf("definition checksum does not match row identity")
	}
	return compiled, nil
}

var _ clientProtocolTemplateRevisionQueries = (*postgresdb.Queries)(nil)
