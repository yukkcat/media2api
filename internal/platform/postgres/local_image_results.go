package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
)

func aggregateLocalImageResult(ctx context.Context, tx pgx.Tx, plan execution.Plan, current media.Result) (media.Result, error) {
	policy := plan.Attempt.Route.ProcessingPolicy.Media
	if policy.LocalImageTotal < 2 || policy.LocalImageIndex != policy.LocalImageTotal {
		return media.Result{}, fmt.Errorf("invalid final local image unit")
	}
	rows, err := tx.Query(ctx, `SELECT (processing_policy_snapshot->'media'->>'local_image_index')::integer,
		completion->'result' FROM attempts
		WHERE tenant_id = $1 AND job_id = $2 AND status = 'SUCCEEDED' AND sequence < $3
		  AND (processing_policy_snapshot->'media'->>'local_image_total')::integer = $4
		ORDER BY sequence`, plan.Job.TenantID, plan.Job.ID, plan.Attempt.Sequence, policy.LocalImageTotal)
	if err != nil {
		return media.Result{}, err
	}
	defer rows.Close()
	parts := make([]media.Result, 0, policy.LocalImageTotal)
	for rows.Next() {
		var index int
		var raw []byte
		if err := rows.Scan(&index, &raw); err != nil {
			return media.Result{}, err
		}
		if index != len(parts)+1 {
			return media.Result{}, fmt.Errorf("unexpected completed local image unit %d", index)
		}
		var part media.Result
		if err := json.Unmarshal(raw, &part); err != nil {
			return media.Result{}, err
		}
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return media.Result{}, err
	}
	if len(parts)+1 != policy.LocalImageTotal {
		return media.Result{}, fmt.Errorf("missing earlier local image results")
	}
	return media.CombineLocalImageResults(append(parts, current))
}
