package postgres

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// ListModelRouting reads a page of Public Models and joins each model's
// current published revision and all route candidates. The SQL page is bounded
// by model identity; this method folds the route rows back into one record per
// model before handing them to the control-plane catalog.
func (repository *OperatorRepository) ListModelRouting(ctx context.Context, query controlplane.ListQuery) ([]controlplane.ModelRoutingRecord, error) {
	if err := repository.validate(query, true, false); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorModelRouting(ctx, postgresdb.ListOperatorModelRoutingParams{TenantID: query.TenantID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator model routing: %w", err)
	}
	result := make([]controlplane.ModelRoutingRecord, 0, len(rows))
	index := make(map[string]int, len(rows))
	for rowIndex, row := range rows {
		position, exists := index[row.ID]
		if !exists {
			created, updated, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
			if err != nil {
				return nil, fmt.Errorf("decode model routing model %d: %w", rowIndex, err)
			}
			result = append(result, controlplane.ModelRoutingRecord{Model: controlplane.PublicModelRecord{ID: row.ID, TenantID: row.TenantID, PublicID: row.PublicID, Status: row.Status, ActiveRevisionID: row.ActiveRevisionID, CreatedAt: created, UpdatedAt: updated}})
			position = len(result) - 1
			index[row.ID] = position
		}
		if row.RevisionID == nil {
			continue
		}
		revision, err := decodeModelRoutingRevision(row)
		if err != nil {
			return nil, fmt.Errorf("decode model routing revision %d: %w", rowIndex, err)
		}
		if result[position].Revision == nil {
			result[position].Revision = &revision
		}
		if row.RouteChannelID != nil {
			route, err := decodeModelRoutingRoute(row)
			if err != nil {
				return nil, fmt.Errorf("decode model routing route %d: %w", rowIndex, err)
			}
			result[position].Routes = append(result[position].Routes, route)
		}
	}
	return result, nil
}

func decodeModelRoutingRevision(row postgresdb.ListOperatorModelRoutingRow) (controlplane.ModelRevisionRecord, error) {
	if row.RevisionTenantID == nil || row.RevisionPublicModelID == nil || row.RevisionNumber == nil || row.RevisionStatus == nil || row.SchedulingDomainID == nil || row.PartialOutputPolicy == nil {
		return controlplane.ModelRevisionRecord{}, fmt.Errorf("revision contains NULL required fields")
	}
	created, err := requiredTimestamp(row.RevisionCreatedAt)
	if err != nil {
		return controlplane.ModelRevisionRecord{}, err
	}
	capabilities, err := decodeCapabilities(row.Capabilities)
	if err != nil {
		return controlplane.ModelRevisionRecord{}, err
	}
	return controlplane.ModelRevisionRecord{ID: *row.RevisionID, TenantID: *row.RevisionTenantID, PublicModelID: *row.RevisionPublicModelID, Revision: int(*row.RevisionNumber), Status: *row.RevisionStatus, SchedulingDomainID: *row.SchedulingDomainID, Capabilities: capabilities, PartialOutputPolicy: *row.PartialOutputPolicy, CreatedAt: created}, nil
}

func decodeModelRoutingRoute(row postgresdb.ListOperatorModelRoutingRow) (controlplane.RouteRecord, error) {
	if row.RouteTenantID == nil || row.RouteModelRevisionID == nil || row.RouteChannelID == nil || row.RoutePriority == nil || row.RouteWeight == nil || row.UpstreamModelID == nil || row.AdapterRevision == nil || row.RouteStatus == nil {
		return controlplane.RouteRecord{}, fmt.Errorf("route contains NULL required fields")
	}
	created, err := requiredTimestamp(row.RouteCreatedAt)
	if err != nil {
		return controlplane.RouteRecord{}, err
	}
	templateRevision := ""
	if row.TemplateRevision != nil {
		templateRevision = *row.TemplateRevision
	}
	return controlplane.RouteRecord{TenantID: *row.RouteTenantID, ModelRevisionID: *row.RouteModelRevisionID, ChannelID: *row.RouteChannelID, Priority: int(*row.RoutePriority), Weight: int(*row.RouteWeight), UpstreamModelID: *row.UpstreamModelID, AdapterRevision: *row.AdapterRevision, TemplateRevision: templateRevision, Status: *row.RouteStatus, CreatedAt: created}, nil
}

var _ controlplane.ModelRoutingRepository = (*OperatorRepository)(nil)
