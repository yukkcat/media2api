package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/reconciliation"
	"github.com/yukkcat/media2api/internal/scheduling"
)

type ReconciliationRepository struct {
	queries *postgresdb.Queries
}

func NewReconciliationRepository(pool *pgxpool.Pool) (*ReconciliationRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &ReconciliationRepository{queries: postgresdb.New(pool)}, nil
}

func (repository *ReconciliationRepository) ClaimPermitReleases(ctx context.Context, request reconciliation.ClaimRequest) ([]reconciliation.PermitReleaseClaim, error) {
	if err := request.Validate(); err != nil {
		return nil, err
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimTerminalRemotePermitReleases(ctx, postgresdb.ClaimTerminalRemotePermitReleasesParams{
		SchedulingDomainID: request.Domain,
		BatchSize:          int32(request.BatchSize),
		LeaseOwner:         &owner,
		LeaseMilliseconds:  request.Lease.Milliseconds(),
	})
	if err != nil {
		return nil, fmt.Errorf("claim terminal remote permit releases: %w", err)
	}
	claims := make([]reconciliation.PermitReleaseClaim, len(rows))
	for index, row := range rows {
		if !row.RemotePermitReleaseLeaseUntil.Valid {
			return nil, fmt.Errorf("claimed remote permit release for Attempt %s has no lease deadline", row.AttemptID)
		}
		claim := reconciliation.PermitReleaseClaim{
			TenantID:   row.TenantID,
			JobID:      row.JobID,
			Owner:      request.Owner,
			Attempt:    int(row.RemotePermitReleaseAttemptCount),
			LeaseUntil: row.RemotePermitReleaseLeaseUntil.Time.UTC(),
			Permit: scheduling.PermitRequest{
				Domain:    row.SchedulingDomainID,
				AttemptID: row.AttemptID,
				Permits:   scheduling.ChannelPermits(row.ChannelID, row.PublicModelID, row.UpstreamModelID, int(row.MaxChannelRemoteOperations)),
			},
		}
		if err := claim.Validate(); err != nil {
			return nil, fmt.Errorf("decode remote permit release claim for Attempt %s: %w", row.AttemptID, err)
		}
		claims[index] = claim
	}
	return claims, nil
}

func (repository *ReconciliationRepository) CompletePermitRelease(ctx context.Context, claim reconciliation.PermitReleaseClaim) error {
	if err := claim.Validate(); err != nil {
		return err
	}
	owner := claim.Owner
	affected, err := repository.queries.CompleteTerminalRemotePermitRelease(ctx, postgresdb.CompleteTerminalRemotePermitReleaseParams{
		TenantID:   claim.TenantID,
		JobID:      claim.JobID,
		AttemptID:  claim.Permit.AttemptID,
		LeaseOwner: &owner,
	})
	if err != nil {
		return fmt.Errorf("complete terminal remote permit release: %w", err)
	}
	if affected != 1 {
		return reconciliation.ErrPermitReleaseLeaseLost
	}
	return nil
}

func (repository *ReconciliationRepository) RetryPermitRelease(ctx context.Context, request reconciliation.RetryRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	owner := request.Owner
	code := request.ErrorCode
	affected, err := repository.queries.RetryTerminalRemotePermitRelease(ctx, postgresdb.RetryTerminalRemotePermitReleaseParams{
		RetryMilliseconds: request.RetryAfter.Milliseconds(),
		ErrorCode:         &code,
		TenantID:          request.TenantID,
		JobID:             request.JobID,
		AttemptID:         request.AttemptID,
		LeaseOwner:        &owner,
	})
	if err != nil {
		return fmt.Errorf("schedule terminal remote permit release retry: %w", err)
	}
	if affected != 1 {
		return reconciliation.ErrPermitReleaseLeaseLost
	}
	return nil
}

var _ reconciliation.Repository = (*ReconciliationRepository)(nil)
