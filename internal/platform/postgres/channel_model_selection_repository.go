package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// SaveChannelModelSelection imports IDs and changes channel membership atomically.
// It does not rewrite an existing model's price/capabilities or accepted Attempts.
func (repository *OperatorRepository) SaveChannelModelSelection(ctx context.Context, request controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return controlplane.ChannelRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = tx.Exec(ctx, `SELECT set_config('lock_timeout','3s',true), set_config('statement_timeout','10s',true)`); err != nil {
		return controlplane.ChannelRecord{}, err
	}
	// Imports into different channels can share model names; serialize allocation
	// in the tenant and lock each model against ordinary revision activation.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 90217))`, request.TenantID); err != nil {
		return controlplane.ChannelRecord{}, err
	}
	queries := repository.queries.WithTx(tx)
	channel, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ChannelRecord{}, controlplane.ErrChannelNotFound
	}
	if err != nil {
		return controlplane.ChannelRecord{}, err
	}
	if channel.ConfigVersion != request.ExpectedVersion {
		return controlplane.ChannelRecord{}, controlplane.ErrChannelVersionConflict
	}
	adapter := channel.AdapterRevision
	if request.TemplateRevision != "" && request.TemplateRevision != channel.TemplateRevision {
		return controlplane.ChannelRecord{}, fmt.Errorf("%w: model routes must use the channel's protocol plugin version", controlplane.ErrInvalidArgument)
	}
	request.TemplateRevision = channel.TemplateRevision
	if len(request.Add)+len(request.Mappings) > 0 {
		if adapter, err = request.ResolveAdapter(channel.Protocol, adapter); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		if err = validateChannelProtocolPlugin(ctx, tx, channel.Protocol, adapter, request.TemplateRevision); err != nil {
			return controlplane.ChannelRecord{}, err
		}
	}
	for _, name := range request.Add {
		if err = importChannelModel(ctx, tx, queries, request, adapter, controlplane.ChannelModelMapping{PublicID: name, UpstreamModelID: name}, false, int(channel.Priority), int(channel.Weight)); err != nil {
			return controlplane.ChannelRecord{}, err
		}
	}
	for _, mapping := range request.Mappings {
		if err = importChannelModel(ctx, tx, queries, request, adapter, mapping, true, int(channel.Priority), int(channel.Weight)); err != nil {
			return controlplane.ChannelRecord{}, err
		}
	}
	for _, revisionID := range request.RemoveRevisionIDs {
		var modelID, publicID string
		err = tx.QueryRow(ctx, `SELECT m.id,m.public_id FROM public_models m JOIN model_revision_routes r
		 ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
		 WHERE m.tenant_id=$1 AND m.deleted_at IS NULL AND r.channel_id=$2 AND r.model_revision_id=$3 FOR UPDATE OF m,r`, request.TenantID, request.ChannelID, revisionID).Scan(&modelID, &publicID)
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.ChannelRecord{}, controlplane.ErrRouteConflict
		}
		if err != nil {
			return controlplane.ChannelRecord{}, err
		}
		if slices.Contains(request.Add, publicID) || slices.ContainsFunc(request.Mappings, func(mapping controlplane.ChannelModelMapping) bool { return mapping.PublicID == publicID }) {
			return controlplane.ChannelRecord{}, fmt.Errorf("%w: cannot add and remove the same model", controlplane.ErrInvalidArgument)
		}
		if err = removeChannelModelRoute(ctx, tx, request.TenantID, modelID, revisionID, request.ChannelID); err != nil {
			return controlplane.ChannelRecord{}, translateSelectionRouteError(err)
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE channels SET config_version=config_version+1, updated_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2`, request.TenantID, request.ChannelID); err != nil {
		return controlplane.ChannelRecord{}, err
	}
	// The current routes and channel config version are authoritative for model
	// selection.
	current, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
	if err != nil {
		return controlplane.ChannelRecord{}, err
	}
	result, err := decodeChannelConfigRow(current)
	if err != nil {
		return controlplane.ChannelRecord{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return controlplane.ChannelRecord{}, err
	}
	return result, nil
}

func removeChannelModelRoute(ctx context.Context, tx pgx.Tx, tenantID, modelID, revisionID, channelID string) error {
	if _, err := cloneChannelRouteRevision(ctx, tx, tenantID, modelID, revisionID, channelID, channelRouteReplacement{Remove: true}); err != nil {
		return err
	}
	// Removing the final association removes the public alias too. Historical
	// revisions are immutable and remain readable by accepted jobs.
	var hasRoutes bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_revision_routes r JOIN public_models m ON m.tenant_id=r.tenant_id AND m.active_revision_id=r.model_revision_id WHERE m.tenant_id=$1 AND m.id=$2)`, tenantID, modelID).Scan(&hasRoutes); err != nil {
		return err
	}
	if hasRoutes {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM client_key_model_grants WHERE tenant_id=$1 AND public_model_id=$2`, tenantID, modelID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE public_models SET status='DISABLED',active_revision_id=NULL,deleted_at=clock_timestamp(),updated_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2`, tenantID, modelID)
	return err
}

func importChannelModel(ctx context.Context, tx pgx.Tx, queries *postgresdb.Queries, request controlplane.ChannelModelSelection, adapter string, mapping controlplane.ChannelModelMapping, explicit bool, defaultPriority, defaultWeight int) error {
	name := mapping.PublicID
	id, err := request.NewIdentity(controlplane.IDPublicModel)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public_models (id,tenant_id,public_id,status) VALUES ($1,$2,$3,'ACTIVE') ON CONFLICT (tenant_id,public_id) WHERE deleted_at IS NULL DO NOTHING`, id, request.TenantID, name)
	if err != nil {
		return translateModelConfigWriteError(err, "import channel model")
	}
	var revisionID *string
	var status string
	err = tx.QueryRow(ctx, `SELECT id,active_revision_id,status FROM public_models WHERE tenant_id=$1 AND public_id=$2 AND deleted_at IS NULL FOR UPDATE`, request.TenantID, name).Scan(&id, &revisionID, &status)
	if err != nil {
		return err
	}

	if mapping.ExpectedRevisionID != "" && (revisionID == nil || *revisionID != mapping.ExpectedRevisionID) {
		return controlplane.ErrRouteConflict
	}
	hadRevision := revisionID != nil
	if revisionID == nil {
		revision, err := request.NewIdentity(controlplane.IDModelRevision)
		if err != nil {
			return err
		}
		defaults := request.RevisionDefaults()
		capabilities, err := json.Marshal(capabilitiesDocument(defaults.Capabilities))
		if err != nil {
			return err
		}
		next, err := queries.NextOperatorModelRevision(ctx, postgresdb.NextOperatorModelRevisionParams{TenantID: request.TenantID, PublicModelID: id})
		if err != nil {
			return err
		}
		_, err = queries.InsertOperatorModelRevision(ctx, postgresdb.InsertOperatorModelRevisionParams{ID: revision, TenantID: request.TenantID, PublicModelID: id, Revision: next, Status: "PUBLISHED", SchedulingDomainID: defaults.SchedulingDomainID, Capabilities: capabilities, PartialOutputPolicy: defaults.PartialOutputPolicy})
		if err != nil {
			return translateModelConfigWriteError(err, "import channel model revision")
		}
		if err = queries.ActivateOperatorPublicModelRevision(ctx, postgresdb.ActivateOperatorPublicModelRevisionParams{TenantID: request.TenantID, PublicModelID: id, RevisionID: &revision}); err != nil {
			return err
		}
		revisionID = &revision
	} else {
		var publishedImage bool
		if err = tx.QueryRow(ctx, `SELECT status='PUBLISHED' AND capabilities->>'media_kind'='image' FROM model_revisions WHERE tenant_id=$1 AND id=$2`, request.TenantID, *revisionID).Scan(&publishedImage); err != nil {
			return err
		}
		if !publishedImage {
			return controlplane.ErrRouteConflict
		}
	}
	// Legacy imports never repoint an alias. Explicit edits require the revision
	// the operator read and publish a fresh tuple, retaining accepted snapshots.
	var upstream, existingAdapter, existingTemplate, routeStatus string
	err = tx.QueryRow(ctx, `SELECT upstream_model_id,adapter_revision,template_revision,status FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3 FOR UPDATE`, request.TenantID, *revisionID, request.ChannelID).Scan(&upstream, &existingAdapter, &existingTemplate, &routeStatus)
	if err == nil {
		strategy := channelRouteReplacement{Priority: mapping.Priority, Weight: mapping.Weight}
		if (mapping.Priority != nil || mapping.Weight != nil) && mapping.ExpectedRevisionID == "" {
			return controlplane.ErrRouteConflict
		}
		if !explicit && (upstream != name || existingAdapter != adapter || existingTemplate != request.TemplateRevision) {
			return controlplane.ErrRouteConflict
		}
		if upstream != mapping.UpstreamModelID || explicit && (existingAdapter != adapter || existingTemplate != request.TemplateRevision) {
			if mapping.ExpectedRevisionID == "" {
				return controlplane.ErrRouteConflict
			}
			strategy.UpstreamModelID, strategy.AdapterRevision, strategy.Status = &mapping.UpstreamModelID, &adapter, &routeStatus
			strategy.TemplateRevision = &request.TemplateRevision
			_, err = cloneChannelRouteRevision(ctx, tx, request.TenantID, id, *revisionID, request.ChannelID, strategy)
			return translateSelectionRouteError(err)
		}
		if !explicit && routeStatus != "ACTIVE" || mapping.Priority != nil || mapping.Weight != nil {
			status := routeStatus
			if !explicit {
				status = "ACTIVE"
			}
			strategy.Status = &status
			_, err = cloneChannelRouteRevision(ctx, tx, request.TenantID, id, *revisionID, request.ChannelID, strategy)
			return translateSelectionRouteError(err)
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if mapping.ExpectedRevisionID != "" {
		return controlplane.ErrRouteConflict
	}
	newRoute := postgresdb.InsertOperatorRouteParams{TenantID: request.TenantID, ModelRevisionID: *revisionID, ChannelID: request.ChannelID, RoutePriority: int32(selectionInt(mapping.Priority, defaultPriority)), RouteWeight: int32(selectionInt(mapping.Weight, defaultWeight)), UpstreamModelID: mapping.UpstreamModelID, AdapterRevision: adapter, TemplateRevision: request.TemplateRevision, Status: "ACTIVE"}
	if hadRevision {
		_, err = cloneChannelRouteRevision(ctx, tx, request.TenantID, id, *revisionID, request.ChannelID, channelRouteReplacement{NewRoute: &newRoute})
	} else {
		_, err = queries.InsertOperatorRoute(ctx, newRoute)
	}
	return translateSelectionRouteError(err)
}

func selectionInt(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

func translateSelectionRouteError(err error) error {
	if err == nil {
		return nil
	}
	return translateRouteConfigWriteError(err, "save selected channel model")
}
