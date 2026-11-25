package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

type channelRouteReplacement struct {
	Remove           bool
	UpstreamModelID  *string
	AdapterRevision  *string
	TemplateRevision *string
	Status           *string
	Priority         *int
	Weight           *int

	NewRoute *postgresdb.InsertOperatorRouteParams
	// Actor and Reason remain source-compatible for older internal callers;
	// configuration audit persistence has been removed.
	Actor  string
	Reason string
}

// updateChannelModelRevisions publishes one revision per affected model, combining
// a Channel binding change and an explicit scheduling-default sync when requested.
func updateChannelModelRevisions(ctx context.Context, tx pgx.Tx, request controlplane.ChannelConfigUpdate, adapter, template string, protocolChanged bool, priority, weight int) error {
	rows, err := tx.Query(ctx, `SELECT m.id,m.active_revision_id FROM public_models m
		 JOIN model_revision_routes r ON r.tenant_id=m.tenant_id AND r.model_revision_id=m.active_revision_id
		 WHERE m.tenant_id=$1 AND r.channel_id=$2 AND ($6::boolean OR r.adapter_revision<>$3 OR $4::boolean OR r.template_revision<>$5)
		 ORDER BY m.id FOR UPDATE OF m`, request.TenantID, request.ChannelID, adapter, protocolChanged, template, request.ApplyRoutingToModels)
	if err != nil {
		return err
	}
	type modelRevision struct{ model, revision string }
	var revisions []modelRevision
	for rows.Next() {
		var current modelRevision
		if err := rows.Scan(&current.model, &current.revision); err != nil {
			rows.Close()
			return err
		}
		revisions = append(revisions, current)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, current := range revisions {
		replacement := channelRouteReplacement{}
		if protocolChanged || request.AdapterRevision != nil || request.TemplateRevision != nil {
			replacement.AdapterRevision = &adapter
			replacement.TemplateRevision = &template
		}
		if request.ApplyRoutingToModels {
			replacement.Priority = &priority
			replacement.Weight = &weight
		}
		if _, err := cloneChannelRouteRevision(ctx, tx, request.TenantID, current.model, current.revision, request.ChannelID, replacement); err != nil {
			return err
		}
	}
	return nil
}

// cloneChannelRouteRevision changes future routing without reinterpreting Jobs
// that already captured sourceRevisionID. Callers hold the tenant model-selection
// advisory lock, then the Channel lock, before acquiring the Public Model lock.
// The transaction owns the new revision, all copied routes and activation.
func cloneChannelRouteRevision(ctx context.Context, tx pgx.Tx, tenantID, publicModelID, sourceRevisionID, targetChannelID string, replacement channelRouteReplacement) (string, error) {
	var activeRevision *string
	if err := tx.QueryRow(ctx, `SELECT active_revision_id FROM public_models WHERE tenant_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE`, tenantID, publicModelID).Scan(&activeRevision); err != nil {
		return "", err
	}
	if activeRevision == nil || *activeRevision != sourceRevisionID {
		return "", controlplane.ErrRouteConflict
	}
	var template string
	err := tx.QueryRow(ctx, `SELECT template_revision FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3 FOR UPDATE`, tenantID, sourceRevisionID, targetChannelID).Scan(&template)
	if errors.Is(err, pgx.ErrNoRows) && replacement.NewRoute != nil {
		template = replacement.NewRoute.TemplateRevision
	} else if errors.Is(err, pgx.ErrNoRows) || (err == nil && replacement.NewRoute != nil) {
		return "", controlplane.ErrRouteConflict
	} else if err != nil {
		return "", err
	}
	if replacement.TemplateRevision != nil {
		template = *replacement.TemplateRevision
	}
	if replacement.AdapterRevision != nil {
		if *replacement.AdapterRevision == "custom-json/v1" && template == "" {
			return "", fmt.Errorf("%w: choose a published template before switching existing models to the JSON plugin", controlplane.ErrInvalidArgument)
		}
		if *replacement.AdapterRevision != "custom-json/v1" {
			template = ""
		}
	}
	revisionID := ulid.Make().String()
	inserted, err := tx.Exec(ctx, `INSERT INTO model_revisions (
	 id,tenant_id,public_model_id,revision,status,scheduling_domain_id,capabilities,
	 partial_output_policy)
	 SELECT $1,tenant_id,public_model_id,(SELECT COALESCE(max(revision),0)+1 FROM model_revisions WHERE tenant_id=$2 AND public_model_id=$3),
	 status,scheduling_domain_id,capabilities,partial_output_policy
	 FROM model_revisions WHERE tenant_id=$2 AND public_model_id=$3 AND id=$4 AND status='PUBLISHED'`, revisionID, tenantID, publicModelID, sourceRevisionID)
	if err != nil {
		return "", err
	}
	if inserted.RowsAffected() != 1 {
		return "", controlplane.ErrRouteConflict
	}
	// A status-only removal first copies the exact route, then disables the new
	// copy. This also works for a legacy stale binding or a retired template.
	copyStatus := replacement.Status
	disableOnly := replacement.NewRoute == nil && replacement.UpstreamModelID == nil && replacement.AdapterRevision == nil && replacement.TemplateRevision == nil && replacement.Status != nil && *replacement.Status == "DISABLED"
	if disableOnly {
		copyStatus = nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO model_revision_routes (
	 tenant_id,model_revision_id,channel_id,route_priority,route_weight,upstream_model_id,adapter_revision,template_revision,
	 status,created_at)
	 SELECT tenant_id,$1,channel_id,
	 CASE WHEN channel_id=$4 THEN COALESCE($9::integer,route_priority) ELSE route_priority END,
	 CASE WHEN channel_id=$4 THEN COALESCE($10::integer,route_weight) ELSE route_weight END,
	 CASE WHEN channel_id=$4 THEN COALESCE($5::text,upstream_model_id) ELSE upstream_model_id END,
	 CASE WHEN channel_id=$4 THEN COALESCE($6::text,adapter_revision) ELSE adapter_revision END,
	 CASE WHEN channel_id=$4 THEN $7 ELSE template_revision END,
	 CASE WHEN channel_id=$4 THEN COALESCE($8::text,status) ELSE status END,created_at
	 FROM model_revision_routes WHERE tenant_id=$2 AND model_revision_id=$3 AND (NOT $11::boolean OR channel_id<>$4)`, revisionID, tenantID, sourceRevisionID, targetChannelID,
		replacement.UpstreamModelID, replacement.AdapterRevision, template, copyStatus, replacement.Priority, replacement.Weight, replacement.Remove)
	if err != nil {
		return "", translateSelectionRouteError(err)
	}
	queries := postgresdb.New(tx)
	if disableOnly {
		if _, err := tx.Exec(ctx, `UPDATE model_revision_routes SET status='DISABLED' WHERE tenant_id=$1 AND model_revision_id=$2 AND channel_id=$3`, tenantID, revisionID, targetChannelID); err != nil {
			return "", translateSelectionRouteError(err)
		}
	}
	if replacement.NewRoute != nil {
		route := *replacement.NewRoute
		route.TenantID, route.ModelRevisionID, route.ChannelID = tenantID, revisionID, targetChannelID
		if _, err := queries.InsertOperatorRoute(ctx, route); err != nil {
			return "", translateSelectionRouteError(err)
		}
	}
	if _, err := queries.SwitchOperatorActiveRevision(ctx, postgresdb.SwitchOperatorActiveRevisionParams{TenantID: tenantID, PublicModelID: publicModelID, RevisionID: &revisionID, ExpectedActiveRevisionID: &sourceRevisionID}); err != nil {
		return "", err
	}
	return revisionID, nil
}
