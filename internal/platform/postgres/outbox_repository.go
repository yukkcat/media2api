package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"

	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const schedulingRebuildLockSeed int64 = 0x4d32415f53434844

var deliveryErrorCodePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

type OutboxRepository struct {
	pool    *pgxpool.Pool
	queries *postgresdb.Queries
}

func NewOutboxRepository(pool *pgxpool.Pool) (*OutboxRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &OutboxRepository{pool: pool, queries: postgresdb.New(pool)}, nil
}

func (repository *OutboxRepository) Claim(ctx context.Context, request scheduling.ClaimRequest) ([]scheduling.OutboxEnvelope, error) {
	if err := validateClaimRequest(request); err != nil {
		return nil, err
	}
	if request.RecoveryDelay > 0 {
		if _, err := repository.queries.RecoverFailedOutbox(ctx, postgresdb.RecoverFailedOutboxParams{
			SchedulingDomainID:   request.Domain,
			RecoveryMilliseconds: request.RecoveryDelay.Milliseconds(),
			BatchSize:            int32(request.BatchSize),
		}); err != nil {
			return nil, fmt.Errorf("recover failed Outbox rows: %w", err)
		}
	}
	if _, err := repository.queries.FailExhaustedOutboxLeases(ctx, postgresdb.FailExhaustedOutboxLeasesParams{
		SchedulingDomainID: request.Domain,
		MaxAttempts:        int32(request.MaxAttempts),
	}); err != nil {
		return nil, fmt.Errorf("fail exhausted Outbox leases: %w", err)
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimOutboxBatch(ctx, postgresdb.ClaimOutboxBatchParams{
		LeaseOwner:         &owner,
		LeaseMilliseconds:  request.Lease.Milliseconds(),
		SchedulingDomainID: request.Domain,
		MaxAttempts:        int32(request.MaxAttempts),
		BatchSize:          int32(request.BatchSize),
	})
	if err != nil {
		return nil, fmt.Errorf("claim Outbox rows: %w", err)
	}
	envelopes := make([]scheduling.OutboxEnvelope, len(rows))
	for index, row := range rows {
		if row.AggregateVersion < 1 {
			return nil, fmt.Errorf("Outbox row %q has an invalid aggregate version", row.ID)
		}
		envelopes[index] = scheduling.OutboxEnvelope{
			OutboxID:         row.ID,
			TenantID:         row.TenantID,
			JobID:            row.AggregateID,
			JobVersion:       uint64(row.AggregateVersion),
			SchedulingDomain: row.SchedulingDomainID,
			Action:           scheduling.Action(row.Action),
			Payload:          append([]byte(nil), row.Payload...),
			AttemptCount:     int(row.AttemptCount),
		}
	}
	return envelopes, nil
}

func (repository *OutboxRepository) Acknowledge(ctx context.Context, owner string, outboxIDs []string) error {
	if err := validateOwner(owner); err != nil {
		return err
	}
	if len(outboxIDs) < 1 || len(outboxIDs) > 1000 {
		return fmt.Errorf("Outbox acknowledgement must contain between 1 and 1000 IDs")
	}
	seen := make(map[string]struct{}, len(outboxIDs))
	for _, id := range outboxIDs {
		if err := validateRawULID("Outbox ID", id); err != nil {
			return err
		}
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("Outbox acknowledgement contains duplicate ID %q", id)
		}
		seen[id] = struct{}{}
	}
	leaseOwner := owner
	acknowledged, err := repository.queries.MarkOutboxDeliveredBatch(ctx, postgresdb.MarkOutboxDeliveredBatchParams{
		OutboxIds:  outboxIDs,
		LeaseOwner: &leaseOwner,
	})
	if err != nil {
		return fmt.Errorf("mark Outbox batch delivered: %w", err)
	}
	if len(acknowledged) != len(outboxIDs) {
		return fmt.Errorf("%w: acknowledged %d of %d rows", scheduling.ErrDeliveryLeaseLost, len(acknowledged), len(outboxIDs))
	}
	return nil
}

func (repository *OutboxRepository) Reject(ctx context.Context, request scheduling.RejectRequest) error {
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if err := validateRawULID("Outbox ID", request.OutboxID); err != nil {
		return err
	}
	if !deliveryErrorCodePattern.MatchString(request.ErrorCode) {
		return fmt.Errorf("Outbox delivery error code is invalid")
	}
	if request.MaxAttempts < 1 || request.MaxAttempts > math.MaxInt32 {
		return fmt.Errorf("maximum Outbox attempts is invalid")
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("Outbox retry delay must be at least one millisecond")
	}
	owner := request.Owner
	errorCode := request.ErrorCode
	_, err := repository.queries.RejectOutboxDelivery(ctx, postgresdb.RejectOutboxDeliveryParams{
		Terminal:          request.Terminal,
		MaxAttempts:       int32(request.MaxAttempts),
		RetryMilliseconds: request.RetryAfter.Milliseconds(),
		ErrorCode:         &errorCode,
		OutboxID:          request.OutboxID,
		LeaseOwner:        &owner,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return scheduling.ErrDeliveryLeaseLost
	}
	if err != nil {
		return fmt.Errorf("reject Outbox delivery: %w", err)
	}
	return nil
}

func (repository *OutboxRepository) ListRebuildPage(ctx context.Context, domain, afterJobID string, pageSize int) ([]scheduling.OutboxEnvelope, error) {
	if _, err := scheduling.ParseDomain(domain); err != nil {
		return nil, err
	}
	if afterJobID != "" {
		if err := validateRawULID("rebuild cursor", afterJobID); err != nil {
			return nil, err
		}
	}
	if pageSize < 1 || pageSize > 1000 {
		return nil, fmt.Errorf("rebuild page size must be between 1 and 1000")
	}
	rows, err := repository.queries.ListLatestNonterminalOutbox(ctx, postgresdb.ListLatestNonterminalOutboxParams{
		SchedulingDomainID: domain,
		AfterJobID:         afterJobID,
		PageSize:           int32(pageSize),
	})
	if err != nil {
		return nil, fmt.Errorf("list latest nonterminal Outbox rows: %w", err)
	}
	envelopes := make([]scheduling.OutboxEnvelope, len(rows))
	for index, row := range rows {
		if row.AggregateVersion < 1 {
			return nil, fmt.Errorf("Outbox row %q has an invalid aggregate version", row.ID)
		}
		envelopes[index] = scheduling.OutboxEnvelope{
			OutboxID:         row.ID,
			TenantID:         row.TenantID,
			JobID:            row.AggregateID,
			JobVersion:       uint64(row.AggregateVersion),
			SchedulingDomain: row.SchedulingDomainID,
			Action:           scheduling.Action(row.Action),
			Payload:          append([]byte(nil), row.Payload...),
			AttemptCount:     int(row.AttemptCount),
		}
	}
	return envelopes, nil
}

func (repository *OutboxRepository) ListRemotePermitRebuildPage(
	ctx context.Context,
	domain string,
	afterAttemptID string,
	pageSize int,
) ([]scheduling.PermitRequest, error) {
	if _, err := scheduling.ParseDomain(domain); err != nil {
		return nil, err
	}
	if afterAttemptID != "" {
		if err := validateRawULID("remote permit rebuild cursor", afterAttemptID); err != nil {
			return nil, err
		}
	}
	if pageSize < 1 || pageSize > 1000 {
		return nil, fmt.Errorf("remote permit rebuild page size must be between 1 and 1000")
	}
	rows, err := repository.queries.ListActiveRemotePermitSnapshots(ctx, postgresdb.ListActiveRemotePermitSnapshotsParams{
		SchedulingDomainID: domain,
		AfterAttemptID:     afterAttemptID,
		PageSize:           int32(pageSize),
	})
	if err != nil {
		return nil, fmt.Errorf("list active remote permit snapshots: %w", err)
	}
	requests := make([]scheduling.PermitRequest, len(rows))
	for index, row := range rows {
		request := scheduling.PermitRequest{
			Domain:    row.SchedulingDomainID,
			AttemptID: row.AttemptID,
			Permits:   scheduling.ChannelPermits(row.ChannelID, row.PublicModelID, row.UpstreamModelID, int(row.MaxChannelRemoteOperations)),
		}
		if err := request.Validate(); err != nil {
			return nil, fmt.Errorf("decode remote permit snapshot for Attempt %s: %w", row.AttemptID, err)
		}
		requests[index] = request
	}
	return requests, nil
}

func (repository *OutboxRepository) AcquireRebuildLock(ctx context.Context, domain string) (scheduling.RebuildLock, bool, error) {
	if _, err := scheduling.ParseDomain(domain); err != nil {
		return nil, false, err
	}
	connection, err := repository.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("acquire scheduler rebuild connection: %w", err)
	}
	var acquired bool
	if err := connection.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, $2))`, domain, schedulingRebuildLockSeed).Scan(&acquired); err != nil {
		connection.Release()
		return nil, false, fmt.Errorf("acquire scheduler rebuild advisory lock: %w", err)
	}
	if !acquired {
		connection.Release()
		return nil, false, nil
	}
	return &postgresRebuildLock{connection: connection, domain: domain}, true, nil
}

type postgresRebuildLock struct {
	mu         sync.Mutex
	connection *pgxpool.Conn
	domain     string
	released   bool
}

func (lock *postgresRebuildLock) Release(ctx context.Context) error {
	lock.mu.Lock()
	defer lock.mu.Unlock()
	if lock.released {
		return fmt.Errorf("scheduler rebuild lock was already released")
	}
	lock.released = true
	var unlocked bool
	err := lock.connection.QueryRow(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, $2))`, lock.domain, schedulingRebuildLockSeed).Scan(&unlocked)
	if err == nil && unlocked {
		lock.connection.Release()
		return nil
	}
	connection := lock.connection.Hijack()
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	closeErr := connection.Close(closeCtx)
	if err != nil {
		return errors.Join(fmt.Errorf("release scheduler rebuild advisory lock: %w", err), closeErr)
	}
	return errors.Join(fmt.Errorf("scheduler rebuild advisory lock was not held"), closeErr)
}

func validateClaimRequest(request scheduling.ClaimRequest) error {
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if _, err := scheduling.ParseDomain(request.Domain); err != nil {
		return err
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 {
		return fmt.Errorf("Outbox batch size must be between 1 and 1000")
	}
	if request.Lease < time.Millisecond {
		return fmt.Errorf("Outbox lease must be at least one millisecond")
	}
	if request.MaxAttempts < 1 || request.MaxAttempts > math.MaxInt32 {
		return fmt.Errorf("maximum Outbox attempts is invalid")
	}
	return nil
}

func validateOwner(owner string) error {
	if len(owner) < 1 || len(owner) > 128 {
		return fmt.Errorf("Outbox lease owner must contain between 1 and 128 bytes")
	}
	return nil
}

func validateRawULID(name, value string) error {
	parsed, err := ulid.ParseStrict(value)
	if err != nil || parsed.String() != value {
		return fmt.Errorf("%s must be a canonical ULID", name)
	}
	return nil
}

var _ scheduling.OutboxStore = (*OutboxRepository)(nil)
var _ scheduling.RebuildSource = (*OutboxRepository)(nil)
