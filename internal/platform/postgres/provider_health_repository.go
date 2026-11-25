package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/retrypolicy"
)

const providerHealthRebuildLockID int64 = 0x4d32415f4845414c

type ProviderHealthRepository struct {
	pool    *pgxpool.Pool
	queries *postgresdb.Queries
}

func NewProviderHealthRepository(pool *pgxpool.Pool) (*ProviderHealthRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &ProviderHealthRepository{pool: pool, queries: postgresdb.New(pool)}, nil
}

func insertProviderHealthObservation(ctx context.Context, queries *postgresdb.Queries, record providerhealth.Record) error {
	if err := record.Validate(); err != nil {
		return fmt.Errorf("invalid Provider Health Observation: %w", err)
	}
	inserted, err := queries.InsertProviderHealthObservation(ctx, postgresdb.InsertProviderHealthObservationParams{
		SourceAttemptEventID:   record.SourceAttemptEventID,
		TenantID:               record.TenantID,
		JobID:                  record.JobID,
		AttemptID:              record.AttemptID,
		ChannelID:              record.ChannelID,
		CredentialID:           record.CredentialID,
		Scope:                  string(record.Scope),
		Signal:                 string(record.Signal),
		UpstreamStatus:         int32(record.UpstreamStatus),
		RetryAfterMilliseconds: record.RetryAfter.Milliseconds(),
		OccurredAt:             timestamptz(record.OccurredAt),
	})
	if err != nil {
		return translateExecutionDatabaseError("insert Provider Health Observation", err)
	}
	if inserted != 1 {
		return fmt.Errorf("Provider Health Observation source event already exists")
	}
	return nil
}

func (repository *ProviderHealthRepository) Claim(ctx context.Context, request providerhealth.ClaimRequest) ([]providerhealth.Observation, error) {
	if err := validateProviderHealthClaim(request); err != nil {
		return nil, err
	}
	if _, err := repository.queries.FailExhaustedProviderHealthLeases(ctx, postgresdb.FailExhaustedProviderHealthLeasesParams{
		MaxAttempts: int32(request.MaxAttempts),
	}); err != nil {
		return nil, fmt.Errorf("fail exhausted Provider Health leases: %w", err)
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimProviderHealthObservationBatch(ctx, postgresdb.ClaimProviderHealthObservationBatchParams{
		MaxAttempts:       int32(request.MaxAttempts),
		BatchSize:         int32(request.BatchSize),
		LeaseOwner:        &owner,
		LeaseMilliseconds: request.Lease.Milliseconds(),
	})
	if err != nil {
		return nil, fmt.Errorf("claim Provider Health Observation rows: %w", err)
	}
	return decodeProviderHealthObservations(rows)
}

func (repository *ProviderHealthRepository) Acknowledge(ctx context.Context, owner string, sequences []int64) error {
	if err := validateProviderHealthOwner(owner); err != nil {
		return err
	}
	if len(sequences) < 1 || len(sequences) > 1000 {
		return fmt.Errorf("Provider Health acknowledgement must contain between 1 and 1000 sequences")
	}
	seen := make(map[int64]struct{}, len(sequences))
	for _, sequence := range sequences {
		if sequence < 1 {
			return fmt.Errorf("Provider Health sequence must be positive")
		}
		if _, duplicate := seen[sequence]; duplicate {
			return fmt.Errorf("Provider Health acknowledgement contains duplicate sequence %d", sequence)
		}
		seen[sequence] = struct{}{}
	}
	leaseOwner := owner
	acknowledged, err := repository.queries.MarkProviderHealthObservationBatchDelivered(ctx, postgresdb.MarkProviderHealthObservationBatchDeliveredParams{
		Sequences: sequences, LeaseOwner: &leaseOwner,
	})
	if err != nil {
		return fmt.Errorf("mark Provider Health Observation batch delivered: %w", err)
	}
	if len(acknowledged) != len(sequences) {
		return fmt.Errorf("%w: acknowledged %d of %d Observations", providerhealth.ErrDeliveryLeaseLost, len(acknowledged), len(sequences))
	}
	return nil
}

func (repository *ProviderHealthRepository) Reject(ctx context.Context, request providerhealth.RejectRequest) error {
	if err := validateProviderHealthOwner(request.Owner); err != nil {
		return err
	}
	if request.Sequence < 1 || !deliveryErrorCodePattern.MatchString(request.ErrorCode) ||
		request.MaxAttempts < 1 || request.MaxAttempts > math.MaxInt32 || request.RetryAfter < time.Millisecond {
		return fmt.Errorf("Provider Health rejection is invalid")
	}
	owner, code := request.Owner, request.ErrorCode
	_, err := repository.queries.RejectProviderHealthObservation(ctx, postgresdb.RejectProviderHealthObservationParams{
		Terminal: request.Terminal, MaxAttempts: int32(request.MaxAttempts),
		RetryMilliseconds: request.RetryAfter.Milliseconds(), ErrorCode: &code,
		Sequence: request.Sequence, LeaseOwner: &owner,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return providerhealth.ErrDeliveryLeaseLost
	}
	if err != nil {
		return fmt.Errorf("reject Provider Health Observation: %w", err)
	}
	return nil
}

func (repository *ProviderHealthRepository) ListRebuildPage(ctx context.Context, afterSequence int64, since time.Time, pageSize int) ([]providerhealth.Observation, error) {
	if afterSequence < 0 || since.IsZero() || pageSize < 1 || pageSize > 1000 {
		return nil, fmt.Errorf("Provider Health rebuild page request is invalid")
	}
	rows, err := repository.queries.ListProviderHealthObservationRebuildPage(ctx, postgresdb.ListProviderHealthObservationRebuildPageParams{
		AfterSequence: afterSequence, Since: timestamptz(since), PageSize: int32(pageSize),
	})
	if err != nil {
		return nil, fmt.Errorf("list Provider Health Observation rebuild page: %w", err)
	}
	return decodeProviderHealthRebuildObservations(rows)
}

func (repository *ProviderHealthRepository) AcquireRebuildLock(ctx context.Context) (providerhealth.RebuildLock, bool, error) {
	connection, err := repository.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("acquire Provider Health rebuild connection: %w", err)
	}
	var acquired bool
	if err := connection.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, providerHealthRebuildLockID).Scan(&acquired); err != nil {
		connection.Release()
		return nil, false, fmt.Errorf("acquire Provider Health rebuild advisory lock: %w", err)
	}
	if !acquired {
		connection.Release()
		return nil, false, nil
	}
	return &providerHealthPostgresLock{connection: connection}, true, nil
}

type providerHealthPostgresLock struct {
	mu         sync.Mutex
	connection *pgxpool.Conn
	released   bool
}

func (lock *providerHealthPostgresLock) Release(ctx context.Context) error {
	lock.mu.Lock()
	defer lock.mu.Unlock()
	if lock.released {
		return fmt.Errorf("Provider Health rebuild lock was already released")
	}
	lock.released = true
	var unlocked bool
	err := lock.connection.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, providerHealthRebuildLockID).Scan(&unlocked)
	if err == nil && unlocked {
		lock.connection.Release()
		return nil
	}
	connection := lock.connection.Hijack()
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	closeErr := connection.Close(closeCtx)
	if err != nil {
		return errors.Join(fmt.Errorf("release Provider Health rebuild advisory lock: %w", err), closeErr)
	}
	return errors.Join(fmt.Errorf("Provider Health rebuild advisory lock was not held"), closeErr)
}

func validateProviderHealthClaim(request providerhealth.ClaimRequest) error {
	if err := validateProviderHealthOwner(request.Owner); err != nil {
		return err
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 || request.Lease < time.Millisecond ||
		request.MaxAttempts < 1 || request.MaxAttempts > math.MaxInt32 {
		return fmt.Errorf("Provider Health claim request is invalid")
	}
	return nil
}

func validateProviderHealthOwner(owner string) error {
	if len(owner) < 1 || len(owner) > 128 {
		return fmt.Errorf("Provider Health lease owner must contain between 1 and 128 bytes")
	}
	return nil
}

func decodeProviderHealthObservations(rows []postgresdb.ClaimProviderHealthObservationBatchRow) ([]providerhealth.Observation, error) {
	observations := make([]providerhealth.Observation, len(rows))
	for index, row := range rows {
		observation := providerhealth.Observation{Sequence: row.Sequence, Record: providerhealth.Record{
			SourceAttemptEventID: row.SourceAttemptEventID, TenantID: row.TenantID, JobID: row.JobID,
			AttemptID: row.AttemptID, ChannelID: row.ChannelID, CredentialID: row.CredentialID,
			Scope: providerhealth.Scope(row.Scope), Signal: providerhealth.Signal(row.Signal),
			UpstreamStatus: int(row.UpstreamStatus),
			RetryAfter:     time.Duration(row.RetryAfterMilliseconds) * time.Millisecond,
			OccurredAt:     row.OccurredAt.Time.UTC(),
		}, AttemptCount: int(row.AttemptCount)}
		applyProviderHealthPolicy(&observation.Record, row.CooldownEnabled, row.CooldownStatusCodes, int(row.CooldownSeconds))
		if err := observation.Validate(); err != nil {
			return nil, fmt.Errorf("decode claimed Provider Health Observation %d: %w", index, err)
		}
		observations[index] = observation
	}
	return observations, nil
}

func decodeProviderHealthRebuildObservations(rows []postgresdb.ListProviderHealthObservationRebuildPageRow) ([]providerhealth.Observation, error) {
	observations := make([]providerhealth.Observation, len(rows))
	for index, row := range rows {
		observation := providerhealth.Observation{Sequence: row.Sequence, Record: providerhealth.Record{
			SourceAttemptEventID: row.SourceAttemptEventID, TenantID: row.TenantID, JobID: row.JobID,
			AttemptID: row.AttemptID, ChannelID: row.ChannelID, CredentialID: row.CredentialID,
			Scope: providerhealth.Scope(row.Scope), Signal: providerhealth.Signal(row.Signal),
			UpstreamStatus: int(row.UpstreamStatus),
			RetryAfter:     time.Duration(row.RetryAfterMilliseconds) * time.Millisecond,
			OccurredAt:     row.OccurredAt.Time.UTC(),
		}, AttemptCount: int(row.AttemptCount)}
		applyProviderHealthPolicy(&observation.Record, row.CooldownEnabled, row.CooldownStatusCodes, int(row.CooldownSeconds))
		if err := observation.Validate(); err != nil {
			return nil, fmt.Errorf("decode Provider Health rebuild Observation %d: %w", index, err)
		}
		observations[index] = observation
	}
	return observations, nil
}

func applyProviderHealthPolicy(record *providerhealth.Record, enabled bool, statusCodes string, seconds int) {
	record.CooldownDisabled = !enabled
	if statusCodes != "" && !retrypolicy.MatchesStatusCodes(statusCodes, record.UpstreamStatus) {
		record.CooldownDisabled = true
	}
	if seconds > 0 {
		record.Cooldown = time.Duration(seconds) * time.Second
	}
}

var _ providerhealth.ObservationStore = (*ProviderHealthRepository)(nil)
var _ providerhealth.RebuildSource = (*ProviderHealthRepository)(nil)
