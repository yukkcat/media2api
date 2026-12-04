package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
)

func resolveLocalImageCompletion(ctx context.Context, tx pgx.Tx, plan execution.Plan, current media.Result) (media.Result, bool, error) {
	policy := plan.Attempt.Route.ProcessingPolicy.Media
	if policy.LocalImageTotal < 1 {
		return current, false, nil
	}
	rows, err := tx.Query(ctx, `SELECT (processing_policy_snapshot->'media'->>'local_image_index')::integer,
		completion->'result' FROM attempts
		WHERE tenant_id = $1 AND job_id = $2 AND status = 'SUCCEEDED' AND sequence < $3
		  AND (processing_policy_snapshot->'media'->>'local_image_total')::integer = $4
		ORDER BY sequence`, plan.Job.TenantID, plan.Job.ID, plan.Attempt.Sequence, policy.LocalImageTotal)
	if err != nil {
		return media.Result{}, false, err
	}
	defer rows.Close()

	parts := make([]media.Result, 0, policy.LocalImageTotal)
	priorFinals := 0
	for rows.Next() {
		var index int
		var raw []byte
		if err := rows.Scan(&index, &raw); err != nil {
			return media.Result{}, false, err
		}
		if index != priorFinals+1 {
			return media.Result{}, false, fmt.Errorf("unexpected completed local image unit %d", index)
		}
		var part media.Result
		if err := json.Unmarshal(raw, &part); err != nil {
			return media.Result{}, false, err
		}
		partFinals, err := resultFinalImageCount(part)
		if err != nil {
			return media.Result{}, false, fmt.Errorf("invalid earlier local image result count: %w", err)
		}
		if partFinals < 1 {
			return media.Result{}, false, fmt.Errorf("invalid earlier local image result count: %d", partFinals)
		}
		priorFinals += partFinals
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return media.Result{}, false, err
	}
	if policy.LocalImageIndex != priorFinals+1 {
		return media.Result{}, false, fmt.Errorf("missing earlier local image results")
	}
	currentFinals, err := resultFinalImageCount(current)
	if err != nil {
		return media.Result{}, false, fmt.Errorf("invalid current local image result count: %w", err)
	}
	if currentFinals < 1 {
		return media.Result{}, false, fmt.Errorf("invalid current local image result count: %d", currentFinals)
	}
	totalFinals := priorFinals + currentFinals
	needsMoreUnits := totalFinals < policy.LocalImageTotal && !plan.Job.CancelRequested
	if !needsMoreUnits && totalFinals >= policy.LocalImageTotal && len(parts) > 0 {
		combined, err := media.CombineLocalImageResults(append(parts, current))
		if err != nil {
			return media.Result{}, false, err
		}
		return combined, false, nil
	}
	return current, needsMoreUnits, nil
}

func resultFinalImageCount(result media.Result) (int, error) {
	if result.ImageContract != nil {
		count := 0
		for _, group := range result.ImageContract.Groups {
			for _, part := range group.Parts {
				if part.Type == "image" && part.Role == "final" {
					count++
				}
			}
		}
		return count, nil
	}
	return result.NativeResponse.FinalImageCount(len(result.Artifacts))
}

func completionFinalImages(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	var doc durableCompletionDocument
	if json.Unmarshal(payload, &doc) != nil || doc.Result == nil {
		return 0
	}
	count, err := resultFinalImageCount(*doc.Result)
	if err != nil {
		return 0
	}
	return count
}
