package redis

import (
	"context"
	cryptorand "crypto/rand"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/scheduling"
)

//go:embed scripts/*.lua
var luaScripts embed.FS

type ProjectionStore struct {
	client         *goredis.Client
	enqueue        *goredis.Script
	enqueueSource  string
	beginEpoch     *goredis.Script
	publishEpoch   *goredis.Script
	reserve        *goredis.Script
	renew          *goredis.Script
	ack            *goredis.Script
	delay          *goredis.Script
	acquirePermits *goredis.Script
	releasePermits *goredis.Script
	restorePermits *goredis.Script
	restoreSource  string
}

func NewProjectionStore(client *goredis.Client) (*ProjectionStore, error) {
	if client == nil {
		return nil, fmt.Errorf("Redis client is required")
	}
	enqueue, enqueueSource, err := loadScript("scripts/enqueue_v1.lua")
	if err != nil {
		return nil, err
	}
	beginEpoch, _, err := loadScript("scripts/begin_epoch_v1.lua")
	if err != nil {
		return nil, err
	}
	publishEpoch, _, err := loadScript("scripts/publish_epoch_v1.lua")
	if err != nil {
		return nil, err
	}
	reserve, _, err := loadScript("scripts/reserve_v1.lua")
	if err != nil {
		return nil, err
	}
	renew, _, err := loadScript("scripts/renew_v1.lua")
	if err != nil {
		return nil, err
	}
	ack, _, err := loadScript("scripts/ack_v1.lua")
	if err != nil {
		return nil, err
	}
	delay, _, err := loadScript("scripts/delay_v1.lua")
	if err != nil {
		return nil, err
	}
	acquirePermits, _, err := loadScript("scripts/acquire_permits_v1.lua")
	if err != nil {
		return nil, err
	}
	releasePermits, _, err := loadScript("scripts/release_permits_v1.lua")
	if err != nil {
		return nil, err
	}
	restorePermits, restoreSource, err := loadScript("scripts/restore_permits_v1.lua")
	if err != nil {
		return nil, err
	}
	return &ProjectionStore{
		client:         client,
		enqueue:        enqueue,
		enqueueSource:  enqueueSource,
		beginEpoch:     beginEpoch,
		publishEpoch:   publishEpoch,
		reserve:        reserve,
		renew:          renew,
		ack:            ack,
		delay:          delay,
		acquirePermits: acquirePermits,
		releasePermits: releasePermits,
		restorePermits: restorePermits,
		restoreSource:  restoreSource,
	}, nil
}

// ReadPermitCount returns a read-only permit count from a ready scheduler projection.
func (store *ProjectionStore) ReadPermitCount(ctx context.Context, domainValue string, scope scheduling.PermitScope, scopeID string) (int, time.Time, error) {
	counts, capturedAt, err := store.ReadPermitCounts(ctx, domainValue, scope, []string{scopeID})
	if err != nil {
		return 0, time.Time{}, err
	}
	return counts[scopeID], capturedAt, nil
}

// ReadPermitCounts shares one bounded pipeline and timestamp across all requested scopes.
func (store *ProjectionStore) ReadPermitCounts(ctx context.Context, domainValue string, scope scheduling.PermitScope, scopeIDs []string) (map[string]int, time.Time, error) {
	if store == nil || store.client == nil {
		return nil, time.Time{}, fmt.Errorf("%w: Redis projection is not configured", scheduling.ErrSchedulerEpochNotReady)
	}
	domain, err := scheduling.ParseDomain(domainValue)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !scope.Valid() {
		return nil, time.Time{}, fmt.Errorf("invalid permit scope %q", scope)
	}
	if len(scopeIDs) < 1 || len(scopeIDs) > 100 {
		return nil, time.Time{}, fmt.Errorf("permit reads require between 1 and 100 scope IDs")
	}
	unique := make(map[string]struct{}, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		parsed, err := ulid.ParseStrict(scopeID)
		if err != nil || parsed.String() != scopeID {
			return nil, time.Time{}, fmt.Errorf("permit scope ID must be a canonical ULID")
		}
		if _, duplicate := unique[scopeID]; duplicate {
			return nil, time.Time{}, fmt.Errorf("permit reads require unique scope IDs")
		}
		unique[scopeID] = struct{}{}
	}
	epochBefore, exists, err := store.ReadEpoch(ctx, domainValue)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !exists || !epochBefore.Ready() {
		return nil, time.Time{}, scheduling.ErrSchedulerEpochNotReady
	}

	commands := make([]*goredis.IntCmd, len(scopeIDs))
	pipe := store.client.Pipeline()
	nowCommand := pipe.Time(ctx)
	for index, scopeID := range scopeIDs {
		commands[index] = pipe.SCard(ctx, domain.PermitKey(scope, scopeID))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		if redisWrongType(err) {
			return nil, time.Time{}, scheduling.ErrRemotePermitStateCorrupt
		}
		return nil, time.Time{}, fmt.Errorf("read permit counts: %w", err)
	}
	capturedAt, err := nowCommand.Result()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read Redis time for permit counts: %w", err)
	}
	counts := make(map[string]int, len(scopeIDs))
	for index, command := range commands {
		count, err := command.Result()
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("read permit count: %w", err)
		}
		if count < 0 || int64(int(count)) != count {
			return nil, time.Time{}, scheduling.ErrInvalidSchedulingResponse
		}
		counts[scopeIDs[index]] = int(count)
	}
	epochAfter, exists, err := store.ReadEpoch(ctx, domainValue)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !exists || !epochAfter.Ready() || epochAfter.Generation != epochBefore.Generation {
		return nil, time.Time{}, scheduling.ErrSchedulerEpochNotReady
	}
	return counts, capturedAt.UTC(), nil
}

// RestorePermits mirrors durable active Attempts into Redis. It is valid only
// for the exact current epoch generation and is intentionally batch-oriented
// so a large rebuild uses one bounded pipeline per PostgreSQL page.
func (store *ProjectionStore) RestorePermits(ctx context.Context, generation string, requests []scheduling.PermitRequest) []error {
	outcomes := make([]error, len(requests))
	if generation == "" {
		for index := range outcomes {
			outcomes[index] = fmt.Errorf("scheduler epoch generation is required")
		}
		return outcomes
	}
	commands := make([]*goredis.Cmd, len(requests))
	pipe := store.client.Pipeline()
	queued := 0
	for index, request := range requests {
		if err := request.Validate(); err != nil {
			outcomes[index] = err
			continue
		}
		domain, _ := scheduling.ParseDomain(request.Domain)
		permits := request.CanonicalPermits()
		keys := make([]string, 0, len(permits)+1)
		keys = append(keys, domain.EpochKey())
		for _, permit := range permits {
			keys = append(keys, domain.PermitKey(permit.Scope, permit.ScopeID))
		}
		commands[index] = pipe.EvalSha(ctx, store.restorePermits.Hash(), keys,
			strconv.Itoa(scheduling.EpochSchemaVersion), generation, request.AttemptID)
		queued++
	}
	if queued != 0 {
		_, _ = pipe.Exec(ctx)
	}
	fallback := store.client.Pipeline()
	fallbackQueued := 0
	for index, command := range commands {
		if command == nil || !isNoScript(command.Err()) {
			continue
		}
		request := requests[index]
		domain, _ := scheduling.ParseDomain(request.Domain)
		permits := request.CanonicalPermits()
		keys := make([]string, 0, len(permits)+1)
		keys = append(keys, domain.EpochKey())
		for _, permit := range permits {
			keys = append(keys, domain.PermitKey(permit.Scope, permit.ScopeID))
		}
		commands[index] = fallback.Eval(ctx, store.restoreSource, keys,
			strconv.Itoa(scheduling.EpochSchemaVersion), generation, request.AttemptID)
		fallbackQueued++
	}
	if fallbackQueued != 0 {
		_, _ = fallback.Exec(ctx)
	}
	for index, command := range commands {
		if command == nil {
			continue
		}
		value, err := command.Result()
		if err != nil {
			outcomes[index] = fmt.Errorf("execute Redis restore-permits script: %w", err)
			continue
		}
		values, err := parseMachineReply(value)
		if err != nil {
			outcomes[index] = err
			continue
		}
		switch values[0] {
		case "RESTORED_NEW", "RESTORED_EXISTING", "RESTORED_PARTIAL":
			if len(values) != 2 {
				outcomes[index] = fmt.Errorf("%w: restore-permits response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
			}
		case "CORRUPT_PERMIT":
			outcomes[index] = scheduling.ErrRemotePermitStateCorrupt
		default:
			outcomes[index] = mapSchedulingCode(values[0])
		}
	}
	return outcomes
}

// ResetPermits removes the previous generation's permit projection while the
// epoch is closed. The following PostgreSQL scan restores a conservative set
// of active Attempts before READY is published; reconciliation may later
// remove an Attempt that became terminal during the scan.
func (store *ProjectionStore) ResetPermits(ctx context.Context, domainValue, generation string) error {
	domain, err := scheduling.ParseDomain(domainValue)
	if err != nil {
		return err
	}
	if generation == "" {
		return fmt.Errorf("scheduler epoch generation is required")
	}
	if err := store.requireRebuildingGeneration(ctx, domainValue, generation); err != nil {
		return err
	}
	var cursor uint64
	pattern := domain.String() + ":permit:*"
	for {
		keys, next, err := store.client.Scan(ctx, cursor, pattern, 512).Result()
		if err != nil {
			return fmt.Errorf("scan previous remote permit projection: %w", err)
		}
		if len(keys) != 0 {
			if err := store.client.Unlink(ctx, keys...).Err(); err != nil {
				return fmt.Errorf("remove previous remote permit projection: %w", err)
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return store.requireRebuildingGeneration(ctx, domainValue, generation)
}

func (store *ProjectionStore) requireRebuildingGeneration(ctx context.Context, domain, generation string) error {
	epoch, exists, err := store.ReadEpoch(ctx, domain)
	if err != nil {
		return err
	}
	if !exists || epoch.State != scheduling.EpochRebuilding || epoch.Generation != generation {
		return scheduling.ErrSchedulerEpochNotReady
	}
	return nil
}

func loadScript(name string) (*goredis.Script, string, error) {
	payload, err := luaScripts.ReadFile(name)
	if err != nil {
		return nil, "", fmt.Errorf("load Redis script %q: %w", name, err)
	}
	source := string(payload)
	return goredis.NewScript(source), source, nil
}

func (store *ProjectionStore) Ping(ctx context.Context) error {
	if err := store.client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("ping Redis: %w", err)
	}
	return nil
}

func (store *ProjectionStore) Project(ctx context.Context, projections []scheduling.Projection) []scheduling.ProjectionOutcome {
	outcomes := make([]scheduling.ProjectionOutcome, len(projections))
	commands := make([]*goredis.Cmd, len(projections))
	pipe := store.client.Pipeline()
	queued := 0
	for index, projection := range projections {
		domain, err := scheduling.ParseDomain(projection.Domain)
		if err == nil {
			err = projection.Item.Validate()
		}
		if err != nil {
			outcomes[index] = scheduling.ProjectionOutcome{Err: err, Terminal: true}
			continue
		}
		commands[index] = pipe.EvalSha(ctx, store.enqueue.Hash(), domain.EnqueueKeys(projection.Item), enqueueArguments(projection.Item)...)
		queued++
	}
	if queued != 0 {
		_, _ = pipe.Exec(ctx)
	}

	fallback := store.client.Pipeline()
	fallbackQueued := 0
	for index, command := range commands {
		if command == nil {
			continue
		}
		if isNoScript(command.Err()) {
			domain, _ := scheduling.ParseDomain(projections[index].Domain)
			commands[index] = fallback.Eval(ctx, store.enqueueSource, domain.EnqueueKeys(projections[index].Item), enqueueArguments(projections[index].Item)...)
			fallbackQueued++
		}
	}
	if fallbackQueued != 0 {
		_, _ = fallback.Exec(ctx)
	}

	for index, command := range commands {
		if command == nil {
			continue
		}
		value, err := command.Result()
		if err != nil {
			outcomes[index] = scheduling.ProjectionOutcome{Err: fmt.Errorf("execute Redis enqueue script: %w", err)}
			continue
		}
		code, _, err := parseScriptResult(value)
		if err != nil {
			outcomes[index] = scheduling.ProjectionOutcome{Err: err, Terminal: true}
			continue
		}
		projectionCode := scheduling.ProjectionCode(code)
		if !projectionCode.Successful() {
			outcomes[index] = scheduling.ProjectionOutcome{Err: fmt.Errorf("Redis enqueue script returned %q", code), Terminal: true}
			continue
		}
		outcomes[index] = scheduling.ProjectionOutcome{Code: projectionCode}
	}
	return outcomes
}

func enqueueArguments(item scheduling.WorkItem) []any {
	return []any{
		strconv.Itoa(item.SchemaVersion),
		item.OutboxID,
		item.JobID,
		strconv.FormatUint(item.JobVersion, 10),
		item.TenantID,
		string(item.Action),
		strconv.Itoa(item.Priority),
		strconv.FormatInt(item.AvailableAt.UTC().UnixMilli(), 10),
	}
}

func (store *ProjectionStore) ReadEpoch(ctx context.Context, domainValue string) (scheduling.Epoch, bool, error) {
	domain, err := scheduling.ParseDomain(domainValue)
	if err != nil {
		return scheduling.Epoch{}, false, err
	}
	fields, err := store.client.HGetAll(ctx, domain.EpochKey()).Result()
	if err != nil {
		return scheduling.Epoch{}, false, fmt.Errorf("read Redis scheduler epoch: %w", err)
	}
	if len(fields) == 0 {
		return scheduling.Epoch{}, false, nil
	}
	if len(fields) != 4 {
		return scheduling.Epoch{}, true, fmt.Errorf("%w: unexpected field count", scheduling.ErrInvalidEpoch)
	}
	schemaVersion, schemaErr := strconv.Atoi(fields["schema_version"])
	changedAtMilliseconds, timeErr := strconv.ParseInt(fields["changed_at_ms"], 10, 64)
	state := scheduling.EpochState(fields["state"])
	generation := fields["generation"]
	if schemaErr != nil || timeErr != nil || changedAtMilliseconds < 1 || generation == "" || len(generation) > 128 ||
		schemaVersion != scheduling.EpochSchemaVersion || (state != scheduling.EpochRebuilding && state != scheduling.EpochReady) {
		return scheduling.Epoch{}, true, scheduling.ErrInvalidEpoch
	}
	return scheduling.Epoch{
		SchemaVersion: schemaVersion,
		State:         state,
		Generation:    generation,
		ChangedAt:     time.UnixMilli(changedAtMilliseconds).UTC(),
	}, true, nil
}

func (store *ProjectionStore) BeginRebuild(ctx context.Context, domainValue, generation string) error {
	if generation == "" || len(generation) > 128 {
		return fmt.Errorf("scheduler epoch generation is invalid")
	}
	domain, err := scheduling.ParseDomain(domainValue)
	if err != nil {
		return err
	}
	value, err := store.beginEpoch.Run(ctx, store.client, []string{domain.EpochKey()}, scheduling.EpochSchemaVersion, generation).Result()
	if err != nil {
		return fmt.Errorf("execute Redis begin-epoch script: %w", err)
	}
	code, _, err := parseScriptResult(value)
	if err != nil {
		return err
	}
	if code != "REBUILD_STARTED" {
		return fmt.Errorf("Redis begin-epoch script returned %q", code)
	}
	return nil
}

func (store *ProjectionStore) PublishReady(ctx context.Context, domainValue, generation string) error {
	if generation == "" || len(generation) > 128 {
		return fmt.Errorf("scheduler epoch generation is invalid")
	}
	domain, err := scheduling.ParseDomain(domainValue)
	if err != nil {
		return err
	}
	value, err := store.publishEpoch.Run(ctx, store.client, []string{domain.EpochKey()}, scheduling.EpochSchemaVersion, generation).Result()
	if err != nil {
		return fmt.Errorf("execute Redis publish-epoch script: %w", err)
	}
	code, _, err := parseScriptResult(value)
	if err != nil {
		return err
	}
	if code != "EPOCH_READY" {
		return fmt.Errorf("Redis publish-epoch script returned %q", code)
	}
	return nil
}

// Reserve claims one visible Work Item and creates a short-lived local action
// lease. The Redis script is the only place that chooses a tenant/job, so all
// fairness and stale-index work remains atomic in the scheduling shard.
func (store *ProjectionStore) Reserve(ctx context.Context, request scheduling.ReservationRequest) (scheduling.Reservation, bool, error) {
	if err := request.Validate(); err != nil {
		return scheduling.Reservation{}, false, err
	}
	domain, _ := scheduling.ParseDomain(request.Domain)
	token, err := newLeaseToken()
	if err != nil {
		return scheduling.Reservation{}, false, fmt.Errorf("generate action lease token: %w", err)
	}
	policy := request.Policy
	value, err := store.reserve.Run(ctx, store.client,
		[]string{domain.EpochKey(), domain.ActiveKey(), domain.DelayedKey(), domain.FairnessKey()},
		strconv.Itoa(scheduling.WorkItemSchemaVersion), token,
		strconv.FormatInt(policy.LeaseDuration.Milliseconds(), 10),
		strconv.Itoa(policy.MaximumStaleItems),
		strconv.Itoa(policy.MaximumExpiredLeases),
		strconv.Itoa(policy.MaximumDelayedPromotes),
		strconv.Itoa(policy.MaximumHighPriorityRun),
	).Result()
	if err != nil {
		return scheduling.Reservation{}, false, fmt.Errorf("execute Redis reserve script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return scheduling.Reservation{}, false, err
	}
	switch values[0] {
	case "EMPTY":
		if len(values) != 2 {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: reserve empty response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.Reservation{}, false, nil
	case "EPOCH_NOT_READY":
		if len(values) != 2 {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: reserve epoch response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.Reservation{}, false, scheduling.ErrSchedulerEpochNotReady
	case "RESERVED":
		if len(values) != 11 {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: reserve response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		now, err := parsePositiveMillis(values[1])
		if err != nil {
			return scheduling.Reservation{}, false, err
		}
		deadline, err := parsePositiveMillis(values[2])
		if err != nil || deadline <= now {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: reserve deadline is invalid", scheduling.ErrInvalidSchedulingResponse)
		}
		item, err := parseReservedWorkItem(values[3:])
		if err != nil {
			return scheduling.Reservation{}, false, err
		}
		reservation := scheduling.Reservation{
			Item: item,
			Lease: scheduling.ActionLease{
				Domain:     domain.String(),
				JobID:      item.JobID,
				OutboxID:   item.OutboxID,
				JobVersion: item.JobVersion,
				Token:      token,
				ExpiresAt:  time.UnixMilli(deadline).UTC(),
			},
			ReservedAt: time.UnixMilli(now).UTC(),
		}
		if err := reservation.Validate(); err != nil {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: %w", scheduling.ErrInvalidSchedulingResponse, err)
		}
		return reservation, true, nil
	default:
		if len(values) != 2 {
			return scheduling.Reservation{}, false, fmt.Errorf("%w: reserve error response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.Reservation{}, false, mapSchedulingCode(values[0])
	}
}

func (store *ProjectionStore) Renew(ctx context.Context, request scheduling.LeaseRenewalRequest) (scheduling.ActionLease, error) {
	if err := request.Validate(); err != nil {
		return scheduling.ActionLease{}, err
	}
	domain, _ := scheduling.ParseDomain(request.Lease.Domain)
	value, err := store.renew.Run(ctx, store.client,
		[]string{domain.ActiveKey(), domain.LeaseKey(request.Lease.JobID)},
		request.Lease.JobID, request.Lease.Token, strconv.FormatInt(request.Duration.Milliseconds(), 10),
	).Result()
	if err != nil {
		return scheduling.ActionLease{}, fmt.Errorf("execute Redis renew script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return scheduling.ActionLease{}, err
	}
	if values[0] != "RENEWED" {
		if len(values) != 2 {
			return scheduling.ActionLease{}, fmt.Errorf("%w: renew error response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.ActionLease{}, mapSchedulingCode(values[0])
	}
	if len(values) != 3 {
		return scheduling.ActionLease{}, fmt.Errorf("%w: renew success response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
	}
	deadline, err := parsePositiveMillis(values[2])
	if err != nil {
		return scheduling.ActionLease{}, err
	}
	lease := request.Lease
	lease.ExpiresAt = time.UnixMilli(deadline).UTC()
	if err := lease.Validate(); err != nil {
		return scheduling.ActionLease{}, fmt.Errorf("%w: renewed lease is invalid: %w", scheduling.ErrInvalidSchedulingResponse, err)
	}
	return lease, nil
}

func (store *ProjectionStore) Acknowledge(ctx context.Context, reservation scheduling.Reservation) (scheduling.AcknowledgementCode, error) {
	if err := reservation.Validate(); err != nil {
		return "", err
	}
	domain, _ := scheduling.ParseDomain(reservation.Lease.Domain)
	value, err := store.ack.Run(ctx, store.client,
		[]string{
			domain.WorkKey(reservation.Item.JobID),
			domain.ActiveKey(),
			domain.DelayedKey(),
			domain.LeaseKey(reservation.Item.JobID),
		},
		strconv.Itoa(scheduling.WorkItemSchemaVersion),
		reservation.Item.JobID,
		reservation.Item.OutboxID,
		strconv.FormatUint(reservation.Item.JobVersion, 10),
		reservation.Lease.Token,
	).Result()
	if err != nil {
		return "", fmt.Errorf("execute Redis acknowledge script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return "", err
	}
	if len(values) != 2 {
		return "", fmt.Errorf("%w: acknowledge response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
	}
	switch scheduling.AcknowledgementCode(values[0]) {
	case scheduling.AcknowledgementConsumed, scheduling.AcknowledgementSuperseded, scheduling.AcknowledgementGone:
		return scheduling.AcknowledgementCode(values[0]), nil
	default:
		return "", mapSchedulingCode(values[0])
	}
}

func (store *ProjectionStore) Delay(ctx context.Context, request scheduling.DelayRequest) (scheduling.DelayCode, error) {
	if err := request.Validate(); err != nil {
		return "", err
	}
	domain, _ := scheduling.ParseDomain(request.Reservation.Lease.Domain)
	availableAt, err := positiveUnixMillis(request.AvailableAt)
	if err != nil {
		return "", err
	}
	item := request.Reservation.Item
	value, err := store.delay.Run(ctx, store.client,
		[]string{domain.WorkKey(item.JobID), domain.ActiveKey(), domain.DelayedKey(), domain.LeaseKey(item.JobID)},
		strconv.Itoa(scheduling.WorkItemSchemaVersion), item.JobID, item.OutboxID,
		strconv.FormatUint(item.JobVersion, 10), request.Reservation.Lease.Token, availableAt,
	).Result()
	if err != nil {
		return "", fmt.Errorf("execute Redis delay script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return "", err
	}
	if len(values) != 2 {
		return "", fmt.Errorf("%w: delay response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
	}
	switch scheduling.DelayCode(values[0]) {
	case scheduling.DelayScheduled, scheduling.DelaySuperseded:
		return scheduling.DelayCode(values[0]), nil
	default:
		return "", mapSchedulingCode(values[0])
	}
}

func (store *ProjectionStore) AcquirePermits(ctx context.Context, request scheduling.PermitRequest) (scheduling.PermitAcquisition, error) {
	if err := request.Validate(); err != nil {
		return scheduling.PermitAcquisition{}, err
	}
	domain, _ := scheduling.ParseDomain(request.Domain)
	permits := request.CanonicalPermits()
	keys := make([]string, 0, len(permits)+1)
	keys = append(keys, domain.EpochKey())
	args := make([]any, 0, len(permits)+1)
	args = append(args, request.AttemptID)
	for _, permit := range permits {
		keys = append(keys, domain.PermitKey(permit.Scope, permit.ScopeID))
		args = append(args, strconv.Itoa(permit.Limit))
	}
	value, err := store.acquirePermits.Run(ctx, store.client, keys, args...).Result()
	if err != nil {
		return scheduling.PermitAcquisition{}, fmt.Errorf("execute Redis acquire-permits script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return scheduling.PermitAcquisition{}, err
	}
	switch values[0] {
	case "ACQUIRED_NEW", "ACQUIRED_EXISTING":
		if len(values) != 2 {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.PermitAcquisition{
			Acquired:   true,
			NewlyAdded: values[0] == "ACQUIRED_NEW",
		}, nil
	case "CAPACITY_EXHAUSTED":
		if len(values) != 3 {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits blocked response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		index, parseErr := strconv.Atoi(values[2])
		if parseErr != nil || index < 1 || index > len(permits) {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits blocked index is invalid", scheduling.ErrInvalidSchedulingResponse)
		}
		blocked := permits[index-1]
		return scheduling.PermitAcquisition{Blocked: &blocked}, scheduling.ErrRemotePermitCapacity
	case "CORRUPT_PERMIT":
		if len(values) != 3 {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits corrupt response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		index, parseErr := strconv.Atoi(values[2])
		if parseErr != nil || index < 0 || index > len(permits) {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits corrupt index is invalid", scheduling.ErrInvalidSchedulingResponse)
		}
		return scheduling.PermitAcquisition{}, scheduling.ErrRemotePermitStateCorrupt
	default:
		if len(values) != 2 {
			return scheduling.PermitAcquisition{}, fmt.Errorf("%w: acquire-permits response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return scheduling.PermitAcquisition{}, mapSchedulingCode(values[0])
	}
}

func (store *ProjectionStore) ReleasePermits(ctx context.Context, request scheduling.PermitRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	domain, _ := scheduling.ParseDomain(request.Domain)
	permits := request.CanonicalPermits()
	keys := make([]string, len(permits)+1)
	keys[0] = domain.EpochKey()
	for index, permit := range permits {
		keys[index+1] = domain.PermitKey(permit.Scope, permit.ScopeID)
	}
	value, err := store.releasePermits.Run(ctx, store.client, keys, request.AttemptID).Result()
	if err != nil {
		return fmt.Errorf("execute Redis release-permits script: %w", err)
	}
	values, err := parseMachineReply(value)
	if err != nil {
		return err
	}
	switch values[0] {
	case "RELEASED":
		if len(values) != 2 {
			return fmt.Errorf("%w: release-permits response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return nil
	case "CORRUPT_PERMIT":
		if len(values) != 3 {
			return fmt.Errorf("%w: release-permits corrupt response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		index, parseErr := strconv.Atoi(values[2])
		if parseErr != nil || index < 1 || index > len(permits) {
			return fmt.Errorf("%w: release-permits corrupt index is invalid", scheduling.ErrInvalidSchedulingResponse)
		}
		return scheduling.ErrRemotePermitStateCorrupt
	default:
		if len(values) != 2 {
			return fmt.Errorf("%w: release-permits response field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
		}
		return mapSchedulingCode(values[0])
	}
}

func newLeaseToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := cryptorand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

func positiveUnixMillis(value time.Time) (string, error) {
	if value.IsZero() || value.UnixMilli() < 1 {
		return "", fmt.Errorf("timestamp must be a positive Unix millisecond")
	}
	return strconv.FormatInt(value.UTC().UnixMilli(), 10), nil
}

func parsePositiveMillis(value string) (int64, error) {
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 1 {
		return 0, fmt.Errorf("%w: timestamp %q is invalid", scheduling.ErrInvalidSchedulingResponse, value)
	}
	return parsed, nil
}

func parseReservedWorkItem(values []string) (scheduling.WorkItem, error) {
	if len(values) != 8 {
		return scheduling.WorkItem{}, fmt.Errorf("%w: reserve Work Item field count %d", scheduling.ErrInvalidSchedulingResponse, len(values))
	}
	schemaVersion, err := strconv.Atoi(values[0])
	if err != nil {
		return scheduling.WorkItem{}, fmt.Errorf("%w: reserve schema version is invalid", scheduling.ErrInvalidSchedulingResponse)
	}
	jobVersion, err := strconv.ParseUint(values[3], 10, 64)
	if err != nil {
		return scheduling.WorkItem{}, fmt.Errorf("%w: reserve Job version is invalid", scheduling.ErrInvalidSchedulingResponse)
	}
	priority, err := strconv.Atoi(values[6])
	if err != nil {
		return scheduling.WorkItem{}, fmt.Errorf("%w: reserve priority is invalid", scheduling.ErrInvalidSchedulingResponse)
	}
	availableAt, err := parsePositiveMillis(values[7])
	if err != nil {
		return scheduling.WorkItem{}, err
	}
	item := scheduling.WorkItem{
		SchemaVersion: schemaVersion,
		OutboxID:      values[1],
		JobID:         values[2],
		JobVersion:    jobVersion,
		TenantID:      values[4],
		Action:        scheduling.Action(values[5]),
		Priority:      priority,
		AvailableAt:   time.UnixMilli(availableAt).UTC(),
	}
	if err := item.Validate(); err != nil {
		return scheduling.WorkItem{}, fmt.Errorf("%w: reserve Work Item: %w", scheduling.ErrInvalidSchedulingResponse, err)
	}
	return item, nil
}

func mapSchedulingCode(code string) error {
	switch code {
	case "EPOCH_NOT_READY":
		return scheduling.ErrSchedulerEpochNotReady
	case "LEASE_LOST":
		return scheduling.ErrActionLeaseLost
	case "CORRUPT_LEASE":
		return scheduling.ErrActionLeaseCorrupt
	case "CORRUPT_PROJECTION":
		return scheduling.ErrSchedulerProjectionCorrupt
	case "CORRUPT_PERMIT":
		return scheduling.ErrRemotePermitStateCorrupt
	case "CAPACITY_EXHAUSTED":
		return scheduling.ErrRemotePermitCapacity
	default:
		return fmt.Errorf("%w: Redis scheduling script returned %q", scheduling.ErrInvalidSchedulingResponse, code)
	}
}

func parseScriptResult(value any) (string, int64, error) {
	values, err := parseMachineReply(value)
	if err != nil || len(values) != 2 {
		if err != nil {
			return "", 0, err
		}
		return "", 0, fmt.Errorf("Redis script returned an invalid response")
	}
	timestamp, err := parsePositiveMillis(values[1])
	if err != nil {
		return "", 0, err
	}
	return values[0], timestamp, nil
}

// parseMachineReply normalizes RESP values emitted by Lua. Redis versions and
// protocol modes may decode bulk strings as string or []byte, so the adapter
// accepts both but rejects every other shape and every empty field.
func parseMachineReply(value any) ([]string, error) {
	var raw []any
	switch typed := value.(type) {
	case []any:
		raw = typed
	case []string:
		raw = make([]any, len(typed))
		for index := range typed {
			raw[index] = typed[index]
		}
	default:
		return nil, fmt.Errorf("%w: Redis script returned %T", scheduling.ErrInvalidSchedulingResponse, value)
	}
	if len(raw) < 2 {
		return nil, fmt.Errorf("%w: Redis script response is too short", scheduling.ErrInvalidSchedulingResponse)
	}
	values := make([]string, len(raw))
	for index, field := range raw {
		switch typed := field.(type) {
		case string:
			values[index] = typed
		case []byte:
			values[index] = string(typed)
		case int64:
			values[index] = strconv.FormatInt(typed, 10)
		case int:
			values[index] = strconv.Itoa(typed)
		default:
			return nil, fmt.Errorf("%w: Redis script response field %d has type %T", scheduling.ErrInvalidSchedulingResponse, index, field)
		}
		if values[index] == "" {
			return nil, fmt.Errorf("%w: Redis script response field %d is empty", scheduling.ErrInvalidSchedulingResponse, index)
		}
	}
	if _, err := strconv.ParseInt(values[1], 10, 64); err != nil {
		return nil, fmt.Errorf("%w: Redis script timestamp %q is invalid", scheduling.ErrInvalidSchedulingResponse, values[1])
	}
	return values, nil
}

func isNoScript(err error) bool {
	return err != nil && (errors.Is(err, goredis.ErrNoScript) || goredis.HasErrorPrefix(err, "NOSCRIPT"))
}

var _ scheduling.BatchProjector = (*ProjectionStore)(nil)
var _ scheduling.EpochStore = (*ProjectionStore)(nil)
var _ scheduling.ActionQueue = (*ProjectionStore)(nil)
var _ scheduling.RemotePermitStore = (*ProjectionStore)(nil)
