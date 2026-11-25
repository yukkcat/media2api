package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Earlier units may finish more than one retention period before the batch ends.
// Cleanup already waits for the Job to terminate; preserve the full delivery
// window when it does. The caller holds the Job lock through that transition.
func extendLocalImageOutputLifetime(ctx context.Context, tx pgx.Tx, tenantID, jobID string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE artifacts AS artifact
		SET expires_at = GREATEST(artifact.expires_at, $3::timestamptz +
			(frozen.policy->'media'->>'output_retention_hours')::integer * interval '1 hour'),
			updated_at = GREATEST(artifact.updated_at, $3::timestamptz), version = artifact.version + 1
		FROM (SELECT processing_policy_snapshot AS policy FROM attempts
			WHERE tenant_id=$1 AND job_id=$2 ORDER BY sequence DESC LIMIT 1) AS frozen
		WHERE artifact.tenant_id=$1 AND artifact.job_id=$2
		  AND artifact.kind='OUTPUT' AND artifact.content_status='AVAILABLE'
		  AND artifact.retention_status='RETAINED' AND artifact.expires_at IS NOT NULL
		  AND frozen.policy->'media'->>'output_save_mode' IN ('ON_DEMAND', 'MANAGED')
		  AND (frozen.policy->'media'->>'local_image_total')::integer > 1
		  AND (frozen.policy->'media'->>'output_retention_hours')::integer > 0`, tenantID, jobID, now.UTC())
	if err != nil {
		return translateExecutionDatabaseError("preserve local image delivery lifetime", err)
	}
	return nil
}
