package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// All model/channel editors share this tenant lock, followed by channel locks,
// then model locks. A single revision publishes the complete configuration.
func (repository *OperatorRepository) modelManagementTx(ctx context.Context, tenant string) (pgx.Tx, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `SELECT set_config('lock_timeout','3s',true), set_config('statement_timeout','10s',true)`); err == nil {
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,90217))`, tenant)
	}
	if err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}

func lockManagedModel(ctx context.Context, tx pgx.Tx, tenant, id string, expected time.Time) (controlplane.PublicModelRecord, error) {
	var model controlplane.PublicModelRecord
	err := tx.QueryRow(ctx, `SELECT id,tenant_id,public_id,status,active_revision_id,created_at,updated_at
	 FROM public_models WHERE tenant_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE`, tenant, id).
		Scan(&model.ID, &model.TenantID, &model.PublicID, &model.Status, &model.ActiveRevisionID, &model.CreatedAt, &model.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model, controlplane.ErrPublicModelNotFound
	}
	if err != nil {
		return model, err
	}
	if !model.UpdatedAt.Equal(expected) {
		return model, controlplane.ErrPublicModelVersionConflict
	}
	return model, nil
}

func modelChannelIDs(ctx context.Context, tx pgx.Tx, tenant, model string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT r.channel_id FROM public_models m JOIN model_revision_routes r
	 ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
	 WHERE m.tenant_id=$1 AND m.id=$2 AND m.deleted_at IS NULL ORDER BY r.channel_id`, tenant, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (repository *OperatorRepository) SaveModelConfiguration(ctx context.Context, request controlplane.ModelConfiguration) (controlplane.PublicModelRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := repository.modelManagementTx(ctx, request.TenantID)
	if err != nil {
		return controlplane.PublicModelRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	queries := repository.queries.WithTx(tx)
	channels, err := modelChannelIDs(ctx, tx, request.TenantID, request.ModelID)
	if err != nil {
		return controlplane.PublicModelRecord{}, err
	}
	for _, route := range request.Routes {
		channels = append(channels, route.ChannelID)
	}
	slices.Sort(channels)
	channels = slices.Compact(channels)
	adapters := map[string]string{}
	for _, id := range channels {
		channel, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.PublicModelRecord{}, controlplane.ErrChannelNotFound
		}
		if err != nil {
			return controlplane.PublicModelRecord{}, err
		}
		for _, route := range request.Routes {
			if route.ChannelID == id {
				if channel.ConfigVersion != route.ExpectedChannelVersion {
					return controlplane.PublicModelRecord{}, controlplane.ErrChannelVersionConflict
				}
				adapter, err := request.Selection.ResolveAdapter(channel.Protocol, channel.AdapterRevision)
				if err != nil {
					return controlplane.PublicModelRecord{}, err
				}
				adapters[id] = adapter
			}
		}
	}
	model := controlplane.PublicModelRecord{TenantID: request.TenantID, PublicID: request.PublicID, Status: request.Status}
	if request.ModelID != "" {
		model, err = lockManagedModel(ctx, tx, request.TenantID, request.ModelID, request.ExpectedUpdatedAt)
		if err != nil {
			return model, err
		}
	} else {
		model.ID, err = request.Selection.NewIdentity(controlplane.IDPublicModel)
		if err != nil {
			return model, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO public_models(id,tenant_id,public_id,status) VALUES($1,$2,$3,$4)`, model.ID, model.TenantID, model.PublicID, model.Status)
		if err != nil {
			return model, translateModelConfigWriteError(err, "create managed model")
		}
	}
	revision, err := request.Selection.NewIdentity(controlplane.IDModelRevision)
	if err != nil {
		return model, err
	}
	if model.ActiveRevisionID != nil {
		result, err := tx.Exec(ctx, `INSERT INTO model_revisions(id,tenant_id,public_model_id,revision,status,scheduling_domain_id,capabilities,
		 partial_output_policy)
		 SELECT $1,tenant_id,public_model_id,(SELECT COALESCE(max(revision),0)+1 FROM model_revisions WHERE tenant_id=$2 AND public_model_id=$3),
		 status,scheduling_domain_id,capabilities,partial_output_policy
		 FROM model_revisions WHERE tenant_id=$2 AND public_model_id=$3 AND id=$4 AND status='PUBLISHED'`, revision, model.TenantID, model.ID, *model.ActiveRevisionID)
		if err != nil {
			return model, err
		}
		if result.RowsAffected() != 1 {
			return model, controlplane.ErrModelRevisionConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO model_revision_routes(tenant_id,model_revision_id,channel_id,route_priority,route_weight,
		 upstream_model_id,adapter_revision,template_revision,status,created_at)
		 SELECT tenant_id,$1,channel_id,route_priority,route_weight,upstream_model_id,adapter_revision,template_revision,
		 status,created_at
		 FROM model_revision_routes WHERE tenant_id=$2 AND model_revision_id=$3`, revision, model.TenantID, *model.ActiveRevisionID)
		if err != nil {
			return model, err
		}
	} else {
		defaults := request.Selection.RevisionDefaults()
		capabilities, err := json.Marshal(capabilitiesDocument(defaults.Capabilities))
		if err != nil {
			return model, err
		}
		next, err := queries.NextOperatorModelRevision(ctx, postgresdb.NextOperatorModelRevisionParams{TenantID: model.TenantID, PublicModelID: model.ID})
		if err != nil {
			return model, err
		}
		_, err = queries.InsertOperatorModelRevision(ctx, postgresdb.InsertOperatorModelRevisionParams{ID: revision, TenantID: model.TenantID, PublicModelID: model.ID, Revision: next, Status: "PUBLISHED", SchedulingDomainID: defaults.SchedulingDomainID, Capabilities: capabilities, PartialOutputPolicy: defaults.PartialOutputPolicy})
		if err != nil {
			return model, err
		}
	}
	selected := make([]string, 0, len(request.Routes))
	for _, route := range request.Routes {
		var configured bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public_models m JOIN model_revision_routes r
          ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
          WHERE m.tenant_id=$1 AND m.deleted_at IS NULL AND r.channel_id=$2 AND r.upstream_model_id=$3)`,
			model.TenantID, route.ChannelID, route.UpstreamModelID).Scan(&configured)
		if err != nil {
			return model, err
		}
		if !configured {
			return model, controlplane.ErrChannelModelNotConfigured
		}
		selected = append(selected, route.ChannelID)
		// Update copied rows only when their protocol fields actually changed. This
		// retains unchanged retired-template routes while still validating edits.
		result, err := tx.Exec(ctx, `UPDATE model_revision_routes SET route_priority=$4,route_weight=$5
		 WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3`, model.TenantID, revision, route.ChannelID, route.Priority, route.Weight)
		if err != nil {
			return model, translateSelectionRouteError(err)
		}
		if result.RowsAffected() == 0 {
			_, err = queries.InsertOperatorRoute(ctx, postgresdb.InsertOperatorRouteParams{TenantID: model.TenantID, ModelRevisionID: revision, ChannelID: route.ChannelID, RoutePriority: int32(route.Priority), RouteWeight: int32(route.Weight), UpstreamModelID: route.UpstreamModelID, AdapterRevision: adapters[route.ChannelID], TemplateRevision: route.TemplateRevision, Status: route.Status})
		} else {
			_, err = tx.Exec(ctx, `UPDATE model_revision_routes SET upstream_model_id=$4,adapter_revision=$5,template_revision=$6,status=$7
			 WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3 AND
			 (upstream_model_id,adapter_revision,template_revision,status) IS DISTINCT FROM ($4::text,$5::text,$6::text,$7::text)`, model.TenantID, revision, route.ChannelID, route.UpstreamModelID, adapters[route.ChannelID], route.TemplateRevision, route.Status)
		}
		if err != nil {
			return model, translateSelectionRouteError(err)
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2 AND NOT(channel_id=ANY($3::text[]))`, model.TenantID, revision, selected); err != nil {
		return model, err
	}
	err = tx.QueryRow(ctx, `UPDATE public_models SET public_id=$3,status=$4,active_revision_id=$5,updated_at=clock_timestamp()
	 WHERE tenant_id=$1 AND id=$2 RETURNING public_id,status,active_revision_id,created_at,updated_at`, model.TenantID, model.ID, request.PublicID, request.Status, revision).
		Scan(&model.PublicID, &model.Status, &model.ActiveRevisionID, &model.CreatedAt, &model.UpdatedAt)
	if err != nil {
		return model, translateModelConfigWriteError(err, "save managed model")
	}
	if err = tx.Commit(ctx); err != nil {
		return model, err
	}
	return model, nil
}

func (repository *OperatorRepository) mutateManagedModel(ctx context.Context, request controlplane.ModelMutation, remove bool) (controlplane.PublicModelRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := repository.modelManagementTx(ctx, request.TenantID)
	if err != nil {
		return controlplane.PublicModelRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	channels, err := modelChannelIDs(ctx, tx, request.TenantID, request.ModelID)
	if err != nil {
		return controlplane.PublicModelRecord{}, err
	}
	for _, channel := range channels {
		if _, err = repository.queries.WithTx(tx).LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: channel}); err != nil {
			return controlplane.PublicModelRecord{}, err
		}
	}
	model, err := lockManagedModel(ctx, tx, request.TenantID, request.ModelID, request.ExpectedUpdatedAt)
	if err != nil {
		return model, err
	}
	if remove {
		if _, err = tx.Exec(ctx, `DELETE FROM client_key_model_grants WHERE tenant_id=$1 AND public_model_id=$2`, model.TenantID, model.ID); err != nil {
			return model, err
		}
		_, err = tx.Exec(ctx, `UPDATE public_models SET status='DISABLED',active_revision_id=NULL,deleted_at=clock_timestamp(),updated_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2`, model.TenantID, model.ID)
	} else {
		err = tx.QueryRow(ctx, `UPDATE public_models SET status=$3,updated_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2 RETURNING status,updated_at`, model.TenantID, model.ID, request.Status).Scan(&model.Status, &model.UpdatedAt)
	}
	if err != nil {
		return model, err
	}
	if err = tx.Commit(ctx); err != nil {
		return model, err
	}
	return model, nil
}

func (repository *OperatorRepository) ChangeModelStatus(ctx context.Context, request controlplane.ModelMutation) (controlplane.PublicModelRecord, error) {
	return repository.mutateManagedModel(ctx, request, false)
}
func (repository *OperatorRepository) DeleteManagedModel(ctx context.Context, request controlplane.ModelMutation) error {
	_, err := repository.mutateManagedModel(ctx, request, true)
	return err
}
