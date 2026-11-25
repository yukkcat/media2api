package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/controlplane"
)

type TemplateCatalogRepository struct{ pool *pgxpool.Pool }

func NewTemplateCatalogRepository(pool *pgxpool.Pool) *TemplateCatalogRepository {
	return &TemplateCatalogRepository{pool: pool}
}

// Both table names come exclusively from this allowlist. A full join also
// includes immutable revisions imported before draft management existed.
func templateCatalogSQL(kind string, detail bool) (string, error) {
	prefix := ""
	switch kind {
	case "client":
		prefix = "client_"
	case "provider":
	default:
		return "", controlplane.ErrInvalidArgument
	}
	definition := "NULL::jsonb"
	if detail {
		definition = "COALESCE(r.definition,d.definition)"
	}
	return fmt.Sprintf(`SELECT COALESCE(r.revision,d.revision), COALESCE(r.protocol,d.protocol),
 COALESCE(r.adapter_revision,d.adapter_revision), COALESCE(r.status,d.status),
 CASE WHEN r.revision IS NULL AND d.status='DRAFT' THEN d.version END,
 encode(COALESCE(r.checksum_sha256,d.checksum_sha256),'hex'), %s,
 COALESCE(d.created_at,r.created_at), COALESCE(r.retired_at,r.published_at,d.updated_at),
 r.published_at, r.retired_at
 FROM %sprotocol_template_drafts d FULL JOIN %sprotocol_templates r USING(revision)`, definition, prefix, prefix), nil
}

func scanTemplate(row pgx.Row, kind string) (controlplane.TemplateRecord, error) {
	item := controlplane.TemplateRecord{Kind: kind}
	err := row.Scan(&item.Revision, &item.Protocol, &item.AdapterRevision, &item.Status, &item.DraftVersion,
		&item.Checksum, &item.Definition, &item.CreatedAt, &item.UpdatedAt, &item.PublishedAt, &item.RetiredAt)
	return item, err
}

func (r *TemplateCatalogRepository) ListTemplates(ctx context.Context, q controlplane.TemplateListQuery) (controlplane.TemplatePage, error) {
	page := controlplane.TemplatePage{Data: []controlplane.TemplateRecord{}}
	sql, err := templateCatalogSQL(q.Kind, false)
	if err != nil {
		return page, err
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	if q.Limit < 1 || q.Limit > 100 || len(q.After) > 128 || (q.Status != "" && q.Status != "DRAFT" && q.Status != "PUBLISHED" && q.Status != "RETIRED") {
		return page, controlplane.ErrInvalidArgument
	}
	sql += ` WHERE COALESCE(r.revision,d.revision) COLLATE "C" > $1 COLLATE "C"
 AND ($2='' OR COALESCE(r.status,d.status)=$2)
 ORDER BY COALESCE(r.revision,d.revision) COLLATE "C" LIMIT $3`
	rows, err := r.pool.Query(ctx, sql, q.After, q.Status, q.Limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanTemplate(rows, q.Kind)
		if err != nil {
			return page, err
		}
		page.Data = append(page.Data, item)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Data) > q.Limit {
		page.Data = page.Data[:q.Limit]
		page.NextAfter = page.Data[q.Limit-1].Revision
	}
	return page, nil
}

func (r *TemplateCatalogRepository) GetTemplate(ctx context.Context, kind, revision string) (controlplane.TemplateRecord, error) {
	sql, err := templateCatalogSQL(kind, true)
	if err != nil || !controlplane.ValidTemplateCatalogRevision(revision) {
		return controlplane.TemplateRecord{}, controlplane.ErrInvalidArgument
	}
	item, err := scanTemplate(r.pool.QueryRow(ctx, sql+` WHERE COALESCE(r.revision,d.revision)=$1`, revision), kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return item, controlplane.ErrTemplateNotFound
	}
	return item, err
}
