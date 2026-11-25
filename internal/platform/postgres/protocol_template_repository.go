package postgres

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

const (
	// MaxProtocolTemplateRevisions bounds startup memory and compilation work.
	// The extra row requested from PostgreSQL makes truncation an explicit
	// startup error instead of silently producing an incomplete Catalog.
	MaxProtocolTemplateRevisions = 1024
	protocolTemplateReadLimit    = MaxProtocolTemplateRevisions + 1
)

type protocolTemplateRevisionQueries interface {
	ListProtocolTemplateRevisions(context.Context, postgresdb.ListProtocolTemplateRevisionsParams) ([]postgresdb.ListProtocolTemplateRevisionsRow, error)
}

// ProtocolTemplateRepository is a read-only PostgreSQL adapter for the
// process-wide Provider Protocol Template Catalog. Publication and retirement
// are intentionally separate control-plane operations; the runtime only loads
// already persisted immutable rows.
type ProtocolTemplateRepository struct {
	queries protocolTemplateRevisionQueries
}

// NewProtocolTemplateRepository creates a bounded, read-only template loader.
func NewProtocolTemplateRepository(pool *pgxpool.Pool) (*ProtocolTemplateRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return newProtocolTemplateRepository(postgresdb.New(pool)), nil
}

func newProtocolTemplateRepository(queries protocolTemplateRevisionQueries) *ProtocolTemplateRepository {
	return &ProtocolTemplateRepository{queries: queries}
}

// LoadCatalog compiles every stored revision and combines it with the
// built-in OpenAI, Gemini, and test revisions. Retired rows remain loaded so
// an already-frozen Attempt can finish after an operator retires a revision;
// route publication must independently prevent new references to retired rows.
func (repository *ProtocolTemplateRepository) LoadCatalog(ctx context.Context) (*providerbuiltin.Catalog, error) {
	if repository == nil || repository.queries == nil {
		return nil, fmt.Errorf("PostgreSQL Protocol Template Repository is not configured")
	}
	if ctx == nil {
		return nil, fmt.Errorf("context is required")
	}
	rows, err := repository.queries.ListProtocolTemplateRevisions(ctx, postgresdb.ListProtocolTemplateRevisionsParams{
		ReadLimit: protocolTemplateReadLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("list Protocol Template revisions: %w", err)
	}
	if len(rows) > MaxProtocolTemplateRevisions {
		return nil, fmt.Errorf("Protocol Template revision count exceeds maximum %d", MaxProtocolTemplateRevisions)
	}
	templates := make([]*providertemplate.Template, 0, len(rows))
	for index, row := range rows {
		compiled, err := compileProtocolTemplateRow(row)
		if err != nil {
			return nil, fmt.Errorf("load Protocol Template revision %d (%q): %w", index, row.Revision, err)
		}
		templates = append(templates, compiled)
	}
	catalog, err := providerbuiltin.NewCatalogWithCustomTemplates(templates...)
	if err != nil {
		return nil, fmt.Errorf("build Provider Protocol Catalog: %w", err)
	}
	return catalog, nil
}

func compileProtocolTemplateRow(row postgresdb.ListProtocolTemplateRevisionsRow) (*providertemplate.Template, error) {
	if strings.TrimSpace(row.Revision) == "" || strings.TrimSpace(row.Revision) != row.Revision {
		return nil, fmt.Errorf("revision is blank or not normalized")
	}
	if row.Protocol != "CUSTOM" {
		return nil, fmt.Errorf("protocol must be CUSTOM")
	}
	if row.AdapterRevision != providertemplate.AdapterRevision {
		return nil, fmt.Errorf("adapter revision must be %q", providertemplate.AdapterRevision)
	}
	switch row.Status {
	case "PUBLISHED", "RETIRED":
	default:
		return nil, fmt.Errorf("status %q is invalid", row.Status)
	}
	if len(row.ChecksumSha256) != 32 {
		return nil, fmt.Errorf("checksum must contain 32 bytes")
	}
	compiled, err := providertemplate.CompileJSON(row.Definition)
	if err != nil {
		return nil, fmt.Errorf("compile definition: %w", err)
	}
	if compiled.Revision() != row.Revision {
		return nil, fmt.Errorf("definition revision does not match row identity")
	}
	if compiled.Definition().Protocol != row.Protocol {
		return nil, fmt.Errorf("definition protocol does not match row identity")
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

var _ protocolTemplateRevisionQueries = (*postgresdb.Queries)(nil)
