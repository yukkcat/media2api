package postgres

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) ListChannelModels(ctx context.Context, query controlplane.ListQuery) ([]controlplane.ChannelModelRecord, error) {
	if err := repository.validate(query, true, true); err != nil {
		return nil, err
	}
	exists, err := repository.queries.OperatorChannelExists(ctx, postgresdb.OperatorChannelExistsParams{TenantID: query.TenantID, ChannelID: query.ParentID})
	if err != nil {
		return nil, fmt.Errorf("read Channel ownership: %w", err)
	}
	if !exists {
		return nil, controlplane.ErrChannelNotFound
	}
	rows, err := repository.queries.ListOperatorChannelModels(ctx, postgresdb.ListOperatorChannelModelsParams{TenantID: query.TenantID, ChannelID: query.ParentID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list Channel model mappings: %w", err)
	}
	result := make([]controlplane.ChannelModelRecord, 0, len(rows))
	for _, row := range rows {
		model, revision, route := row.PublicModel, row.ModelRevision, row.ModelRevisionRoute
		created, updated, err := requiredTimes(model.CreatedAt, model.UpdatedAt)
		if err != nil {
			return nil, err
		}
		revisionCreated, err := requiredTimestamp(revision.CreatedAt)
		if err != nil {
			return nil, err
		}
		routeCreated, err := requiredTimestamp(route.CreatedAt)
		if err != nil {
			return nil, err
		}
		capabilities, err := decodeCapabilities(revision.Capabilities)
		if err != nil {
			return nil, err
		}
		result = append(result, controlplane.ChannelModelRecord{
			Model:    controlplane.PublicModelRecord{ID: model.ID, TenantID: model.TenantID, PublicID: model.PublicID, Status: model.Status, ActiveRevisionID: model.ActiveRevisionID, CreatedAt: created, UpdatedAt: updated},
			Revision: controlplane.ModelRevisionRecord{ID: revision.ID, TenantID: revision.TenantID, PublicModelID: revision.PublicModelID, Revision: int(revision.Revision), Status: revision.Status, SchedulingDomainID: revision.SchedulingDomainID, Capabilities: capabilities, PartialOutputPolicy: revision.PartialOutputPolicy, CreatedAt: revisionCreated},
			Route:    controlplane.RouteRecord{TenantID: route.TenantID, ModelRevisionID: route.ModelRevisionID, ChannelID: route.ChannelID, Priority: int(route.RoutePriority), Weight: int(route.RouteWeight), UpstreamModelID: route.UpstreamModelID, AdapterRevision: route.AdapterRevision, TemplateRevision: route.TemplateRevision, Status: route.Status, CreatedAt: routeCreated},
		})
	}
	return result, nil
}

var _ controlplane.ChannelModelsRepository = (*OperatorRepository)(nil)
