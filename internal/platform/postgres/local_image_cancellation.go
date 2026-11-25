package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/scheduling"
)

// Keep the accepted provider result recoverable while preventing further units.
func (repository *JobControlRepository) stopLocalImagesAfterTransfer(ctx context.Context, tx pgx.Tx, request jobcontrol.CancelRequest, tenantID, jobID, eventID, outboxID string, current cancellationJobRow) error {
	if current.CancelRequested {
		return nil
	}
	var version int64
	err := tx.QueryRow(ctx, `UPDATE jobs SET cancel_requested=true, version=version+1, updated_at=$1
		WHERE tenant_id=$2 AND id=$3 AND version=$4 AND status='STORING_ARTIFACTS' RETURNING version`, request.Now.UTC(), tenantID, jobID, current.Version).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Job changed while stopping local images")
	}
	if err != nil {
		return translateJobControlDatabaseError("stop local images after transfer", err)
	}
	queries := repository.queries.WithTx(tx)
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID: eventID, TenantID: tenantID, JobID: jobID, JobVersion: version,
		Type: "JOB_CANCEL_REQUESTED", OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return translateJobControlDatabaseError("record local image cancellation", err)
	}
	return insertExecutionOutbox(ctx, queries, executionOutbox{
		ID: outboxID, TenantID: tenantID, JobID: jobID, JobVersion: uint64(version),
		SchedulingDomainID: current.SchedulingDomainID, Priority: scheduling.MinimumPriority,
		AvailableAt: request.Now, CreatedAt: request.Now,
	})
}
