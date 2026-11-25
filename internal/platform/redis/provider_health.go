package redis

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yukkcat/media2api/internal/providerhealth"
)

const (
	providerHealthPrefix      = "m2a:{provider-health}:"
	providerHealthEpochKey    = providerHealthPrefix + "epoch:v1"
	providerHealthStatePrefix = providerHealthPrefix + "state:v1:"
)

type ProviderHealthStore struct {
	client        *goredis.Client
	policy        providerhealth.Policy
	apply         *goredis.Script
	applySource   string
	beginEpoch    *goredis.Script
	beginSource   string
	publishEpoch  *goredis.Script
	publishSource string
}

func NewProviderHealthStore(client *goredis.Client, policy providerhealth.Policy) (*ProviderHealthStore, error) {
	if client == nil {
		return nil, fmt.Errorf("Redis client is required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	apply, applySource, err := loadScript("scripts/apply_provider_health_v1.lua")
	if err != nil {
		return nil, err
	}
	beginEpoch, beginSource, err := loadScript("scripts/begin_epoch_v1.lua")
	if err != nil {
		return nil, err
	}
	publishEpoch, publishSource, err := loadScript("scripts/publish_epoch_v1.lua")
	if err != nil {
		return nil, err
	}
	return &ProviderHealthStore{
		client: client, policy: policy, apply: apply, applySource: applySource,
		beginEpoch: beginEpoch, beginSource: beginSource,
		publishEpoch: publishEpoch, publishSource: publishSource,
	}, nil
}

func (store *ProviderHealthStore) Apply(ctx context.Context, observations []providerhealth.Observation) []error {
	return store.project(ctx, "STEADY", "", observations)
}

func (store *ProviderHealthStore) Restore(ctx context.Context, generation string, observations []providerhealth.Observation) []error {
	if strings.TrimSpace(generation) == "" || generation != strings.TrimSpace(generation) {
		outcomes := make([]error, len(observations))
		for index := range outcomes {
			outcomes[index] = fmt.Errorf("Provider Health generation is required")
		}
		return outcomes
	}
	return store.project(ctx, "REBUILD", generation, observations)
}

func (store *ProviderHealthStore) project(ctx context.Context, mode, generation string, observations []providerhealth.Observation) []error {
	outcomes := make([]error, len(observations))
	commands := make([]*goredis.Cmd, len(observations))
	pipe := store.client.Pipeline()
	queued := 0
	for index, observation := range observations {
		if err := observation.Validate(); err != nil {
			outcomes[index] = err
			continue
		}
		keys := store.observationKeys(observation)
		commands[index] = pipe.EvalSha(ctx, store.apply.Hash(), keys, store.observationArguments(mode, generation, observation)...)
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
		observation := observations[index]
		commands[index] = fallback.Eval(ctx, store.applySource, store.observationKeys(observation), store.observationArguments(mode, generation, observation)...)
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
			outcomes[index] = fmt.Errorf("execute Redis Provider Health script: %w", err)
			continue
		}
		code, err := parseProviderHealthReply(value)
		if err != nil {
			outcomes[index] = err
			continue
		}
		switch code {
		case "APPLIED", "STALE":
		case "EPOCH_NOT_READY":
			outcomes[index] = providerhealth.ErrProjectionNotReady
		case "CORRUPT_PROJECTION":
			outcomes[index] = providerhealth.ErrProjectionCorrupt
		default:
			outcomes[index] = fmt.Errorf("%w: Redis Provider Health script returned %q", providerhealth.ErrProjectionCorrupt, code)
		}
	}
	return outcomes
}

func (store *ProviderHealthStore) observationKeys(observation providerhealth.Observation) []string {
	keys := []string{providerHealthEpochKey}
	for _, target := range observation.Targets() {
		keys = append(keys, providerHealthKey(target))
	}
	return keys
}

func (store *ProviderHealthStore) observationArguments(mode, generation string, observation providerhealth.Observation) []any {
	base, maximum, retry := store.policy.BaseCooldown, store.policy.MaximumCooldown, store.policy.MaximumRetryAfter
	if observation.CooldownDisabled {
		base, maximum, retry = 0, 0, 0
	} else if observation.Cooldown > 0 {
		base, maximum = observation.Cooldown, observation.Cooldown
	}
	ttl := max(store.policy.StateTTL, maximum+time.Minute, retry+time.Minute)
	return []any{
		strconv.Itoa(providerhealth.SchemaVersion), mode, generation,
		strconv.FormatInt(observation.Sequence, 10), string(observation.Signal),
		strconv.FormatInt(observation.RetryAfter.Milliseconds(), 10),
		strconv.FormatInt(observation.OccurredAt.UnixMilli(), 10),
		strconv.FormatInt(base.Milliseconds(), 10),
		strconv.FormatInt(maximum.Milliseconds(), 10),
		strconv.FormatInt(retry.Milliseconds(), 10),
		strconv.FormatInt(store.policy.FailureWindow.Milliseconds(), 10),
		strconv.FormatInt(ttl.Milliseconds(), 10),
	}
}

func (store *ProviderHealthStore) Read(ctx context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
	if len(targets) > providerhealth.MaximumSnapshotTargets {
		return providerhealth.Snapshot{}, fmt.Errorf("Provider Health read exceeds %d targets", providerhealth.MaximumSnapshotTargets)
	}
	unique := make(map[providerhealth.Target]struct{}, len(targets))
	for index, target := range targets {
		if err := target.Validate(); err != nil {
			return providerhealth.Snapshot{}, fmt.Errorf("Provider Health read target %d: %w", index, err)
		}
		if _, duplicate := unique[target]; duplicate {
			return providerhealth.Snapshot{}, fmt.Errorf("Provider Health read contains a duplicate target")
		}
		unique[target] = struct{}{}
	}
	epochBefore, exists, err := store.ReadEpoch(ctx)
	if err != nil {
		return providerhealth.Snapshot{}, err
	}
	if !exists || !epochBefore.Ready() {
		return providerhealth.Snapshot{}, providerhealth.ErrProjectionNotReady
	}

	type stateCommands struct {
		fields *goredis.MapStringStringCmd
		ttl    *goredis.DurationCmd
	}
	commands := make([]stateCommands, len(targets))
	pipe := store.client.Pipeline()
	nowCommand := pipe.Time(ctx)
	for index, target := range targets {
		key := providerHealthKey(target)
		commands[index] = stateCommands{fields: pipe.HGetAll(ctx, key), ttl: pipe.PTTL(ctx, key)}
	}
	_, _ = pipe.Exec(ctx)
	capturedAt, err := nowCommand.Result()
	if err != nil {
		return providerhealth.Snapshot{}, fmt.Errorf("read Redis time for Provider Health Snapshot: %w", err)
	}
	states := make([]providerhealth.State, 0, len(targets))
	for index, command := range commands {
		fields, fieldsErr := command.fields.Result()
		ttl, ttlErr := command.ttl.Result()
		if fieldsErr != nil || ttlErr != nil {
			if redisWrongType(fieldsErr) || redisWrongType(ttlErr) {
				return providerhealth.Snapshot{}, providerhealth.ErrProjectionCorrupt
			}
			return providerhealth.Snapshot{}, errors.Join(fieldsErr, ttlErr)
		}
		if len(fields) == 0 && ttl == -2*time.Nanosecond {
			continue
		}
		if len(fields) == 0 || ttl < 0 {
			return providerhealth.Snapshot{}, providerhealth.ErrProjectionCorrupt
		}
		state, err := decodeProviderHealthState(targets[index], fields)
		if err != nil {
			return providerhealth.Snapshot{}, err
		}
		states = append(states, state)
	}
	epochAfter, exists, err := store.ReadEpoch(ctx)
	if err != nil {
		return providerhealth.Snapshot{}, err
	}
	if !exists || !epochAfter.Ready() || epochAfter.Generation != epochBefore.Generation {
		return providerhealth.Snapshot{}, providerhealth.ErrProjectionNotReady
	}
	return providerhealth.NewSnapshot(capturedAt.UTC(), epochBefore.Generation, targets, states)
}

func (store *ProviderHealthStore) ReadEpoch(ctx context.Context) (providerhealth.Epoch, bool, error) {
	fields, err := store.client.HGetAll(ctx, providerHealthEpochKey).Result()
	if err != nil {
		if redisWrongType(err) {
			return providerhealth.Epoch{}, true, providerhealth.ErrProjectionCorrupt
		}
		return providerhealth.Epoch{}, false, fmt.Errorf("read Provider Health epoch: %w", err)
	}
	if len(fields) == 0 {
		return providerhealth.Epoch{}, false, nil
	}
	if len(fields) != 4 || fields["schema_version"] != strconv.Itoa(providerhealth.SchemaVersion) {
		return providerhealth.Epoch{}, true, providerhealth.ErrProjectionCorrupt
	}
	changedMillis, err := strconv.ParseInt(fields["changed_at_ms"], 10, 64)
	if err != nil || changedMillis < 1 || strings.TrimSpace(fields["generation"]) == "" {
		return providerhealth.Epoch{}, true, providerhealth.ErrProjectionCorrupt
	}
	epoch := providerhealth.Epoch{
		SchemaVersion: providerhealth.SchemaVersion, State: providerhealth.EpochState(fields["state"]),
		Generation: fields["generation"], ChangedAt: time.UnixMilli(changedMillis).UTC(),
	}
	if epoch.State != providerhealth.EpochRebuilding && epoch.State != providerhealth.EpochReady {
		return providerhealth.Epoch{}, true, providerhealth.ErrProjectionCorrupt
	}
	return epoch, true, nil
}

func (store *ProviderHealthStore) BeginRebuild(ctx context.Context, generation string) error {
	if strings.TrimSpace(generation) == "" || generation != strings.TrimSpace(generation) {
		return fmt.Errorf("Provider Health generation is required")
	}
	value, err := runScriptWithFallback(ctx, store.client, store.beginEpoch, store.beginSource,
		[]string{providerHealthEpochKey}, strconv.Itoa(providerhealth.SchemaVersion), generation)
	if err != nil {
		return fmt.Errorf("execute Redis Provider Health begin-epoch script: %w", err)
	}
	code, err := parseProviderHealthReply(value)
	if err != nil {
		return err
	}
	if code != "REBUILD_STARTED" {
		return fmt.Errorf("%w: Provider Health begin-epoch returned %q", providerhealth.ErrProjectionCorrupt, code)
	}
	return nil
}

func (store *ProviderHealthStore) Reset(ctx context.Context, generation string) error {
	if err := store.requireRebuildingEpoch(ctx, generation); err != nil {
		return err
	}
	var cursor uint64
	for {
		keys, next, err := store.client.Scan(ctx, cursor, providerHealthStatePrefix+"*", 500).Result()
		if err != nil {
			return fmt.Errorf("scan Provider Health keys: %w", err)
		}
		if len(keys) != 0 {
			if err := store.client.Unlink(ctx, keys...).Err(); err != nil {
				return fmt.Errorf("reset Provider Health keys: %w", err)
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return store.requireRebuildingEpoch(ctx, generation)
}

func (store *ProviderHealthStore) PublishReady(ctx context.Context, generation string) error {
	value, err := runScriptWithFallback(ctx, store.client, store.publishEpoch, store.publishSource,
		[]string{providerHealthEpochKey}, strconv.Itoa(providerhealth.SchemaVersion), generation)
	if err != nil {
		return fmt.Errorf("execute Redis Provider Health publish-epoch script: %w", err)
	}
	code, err := parseProviderHealthReply(value)
	if err != nil {
		return err
	}
	if code != "EPOCH_READY" {
		return fmt.Errorf("%w: Provider Health publish-epoch returned %q", providerhealth.ErrProjectionNotReady, code)
	}
	return nil
}

func (store *ProviderHealthStore) requireRebuildingEpoch(ctx context.Context, generation string) error {
	epoch, exists, err := store.ReadEpoch(ctx)
	if err != nil {
		return err
	}
	if !exists || epoch.State != providerhealth.EpochRebuilding || epoch.Generation != generation {
		return providerhealth.ErrProjectionNotReady
	}
	return nil
}

func providerHealthKey(target providerhealth.Target) string {
	if target.Scope == providerhealth.ScopeChannel {
		return providerHealthStatePrefix + "tenant:" + target.TenantID + ":channel:" + target.ChannelID
	}
	return providerHealthStatePrefix + "tenant:" + target.TenantID + ":channel:" + target.ChannelID + ":credential:" + target.CredentialID
}

func decodeProviderHealthState(target providerhealth.Target, fields map[string]string) (providerhealth.State, error) {
	want := []string{"consecutive_failures", "cooldown_until_ms", "last_sequence", "schema_version", "signal", "updated_at_ms"}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if fmt.Sprint(keys) != fmt.Sprint(want) || fields["schema_version"] != strconv.Itoa(providerhealth.SchemaVersion) {
		return providerhealth.State{}, providerhealth.ErrProjectionCorrupt
	}
	sequence, sequenceErr := strconv.ParseInt(fields["last_sequence"], 10, 64)
	failures, failuresErr := strconv.Atoi(fields["consecutive_failures"])
	cooldownMillis, cooldownErr := strconv.ParseInt(fields["cooldown_until_ms"], 10, 64)
	updatedMillis, updatedErr := strconv.ParseInt(fields["updated_at_ms"], 10, 64)
	if errors.Join(sequenceErr, failuresErr, cooldownErr, updatedErr) != nil || updatedMillis < 1 || cooldownMillis < 0 {
		return providerhealth.State{}, providerhealth.ErrProjectionCorrupt
	}
	state := providerhealth.State{
		Target: target, LastSequence: sequence, ConsecutiveFailures: failures,
		Signal: providerhealth.Signal(fields["signal"]), UpdatedAt: time.UnixMilli(updatedMillis).UTC(),
	}
	if cooldownMillis != 0 {
		state.CooldownUntil = time.UnixMilli(cooldownMillis).UTC()
	}
	if err := state.Validate(); err != nil {
		return providerhealth.State{}, fmt.Errorf("%w: %w", providerhealth.ErrProjectionCorrupt, err)
	}
	return state, nil
}

func parseProviderHealthReply(value any) (string, error) {
	values, err := parseMachineReply(value)
	if err != nil {
		return "", fmt.Errorf("%w: %w", providerhealth.ErrProjectionCorrupt, err)
	}
	return values[0], nil
}

func runScriptWithFallback(ctx context.Context, client *goredis.Client, script *goredis.Script, source string, keys []string, args ...any) (any, error) {
	value, err := script.Run(ctx, client, keys, args...).Result()
	if isNoScript(err) {
		return client.Eval(ctx, source, keys, args...).Result()
	}
	return value, err
}

func redisWrongType(err error) bool {
	return err != nil && goredis.HasErrorPrefix(err, "WRONGTYPE")
}

var _ providerhealth.Reader = (*ProviderHealthStore)(nil)
var _ providerhealth.Projector = (*ProviderHealthStore)(nil)
var _ providerhealth.EpochStore = (*ProviderHealthStore)(nil)
