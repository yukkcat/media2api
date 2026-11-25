package postgres

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// ListPublicModelsByIDs returns live Public Models owned by one Tenant. The
// runtime endpoint uses this narrow catalog seam so polling it does not load
// revisions or route candidates.
func (repository *OperatorRepository) ListPublicModelsByIDs(ctx context.Context, tenantID string, modelIDs []string) ([]controlplane.PublicModelRecord, error) {
	if repository == nil || repository.pool == nil {
		return nil, controlplane.ErrModelConfigUnavailable
	}
	rows, err := repository.queries.ListOperatorPublicModelsByIDs(ctx, postgresdb.ListOperatorPublicModelsByIDsParams{TenantID: tenantID, ModelIds: modelIDs})
	if err != nil {
		return nil, fmt.Errorf("list runtime Public Models: %w", err)
	}

	result := make([]controlplane.PublicModelRecord, 0, len(modelIDs))
	for index, row := range rows {
		created, updated, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode runtime Public Model %d: %w", index, err)
		}
		result = append(result, controlplane.PublicModelRecord{
			ID: row.ID, TenantID: row.TenantID, PublicID: row.PublicID, Status: row.Status,
			ActiveRevisionID: row.ActiveRevisionID, CreatedAt: created, UpdatedAt: updated,
		})
	}
	return result, nil
}
