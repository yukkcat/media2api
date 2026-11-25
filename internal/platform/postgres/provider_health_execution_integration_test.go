package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/providerhealth"
)

// TestPostgresPrepareCoolingChannelLeavesTheJobUntouched verifies the
// admission boundary: health is read before the execution transaction, but a
// cooling Route must not create an Attempt or mutate the Job while waiting.
func TestPostgresPrepareCoolingChannelLeavesTheJobUntouched(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	credentialID := executionFixtureRouteCredential(t, fixture, channelID)
	capturedAt := fixture.now.UTC()
	retryAt := capturedAt.Add(45 * time.Second)
	reader := executionHealthReaderFunc(func(_ context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
		assertExecutionHealthTargets(t, targets, fixture.tenantID, channelID, credentialID)
		return providerhealth.NewSnapshot(capturedAt, "health-integration-channel-cooldown", targets, []providerhealth.State{{
			Target:              providerhealth.ChannelTarget(fixture.tenantID, channelID),
			LastSequence:        41,
			ConsecutiveFailures: 2,
			CooldownUntil:       retryAt,
			Signal:              providerhealth.SignalTransport,
			UpdatedAt:           capturedAt.Add(-time.Second),
		}})
	})
	repository := newHealthAwareExecutionRepository(t, fixture, reader)
	before := readExecutionPreparationState(t, fixture)

	_, err := repository.Prepare(context.Background(), execution.PrepareRequest{
		Work:                              fixture.work,
		AttemptID:                         ulid.Make().String(),
		JobEventID:                        ulid.Make().String(),
		AttemptEventID:                    ulid.Make().String(),
		CapabilityRejectionJobEventID:     ulid.Make().String(),
		CapabilityRejectionAttemptEventID: ulid.Make().String(),
		OutboxID:                          ulid.Make().String(),
		Now:                               fixture.now,
	})
	if err == nil || !errors.Is(err, execution.ErrRoutesCooling) {
		t.Fatalf("Prepare() error = %v, want ErrRoutesCooling", err)
	}
	wantRetryAt, ok := execution.RouteCooldownRetryAt(err)
	if !ok || !wantRetryAt.Equal(retryAt) {
		t.Fatalf("Prepare() retry deadline = %v, want %v", wantRetryAt, retryAt)
	}

	after := readExecutionPreparationState(t, fixture)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("cooling Prepare mutated execution state:\nbefore: %+v\nafter:  %+v", before, after)
	}
}

// Credential cooldowns are narrower than Channel cooldowns. The compatible
// Channel remains available, but its only Credential must still block a new
// Attempt and preserve the exact retry deadline.
func TestPostgresPrepareCoolingCredentialLeavesTheJobUntouched(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	credentialID := executionFixtureRouteCredential(t, fixture, channelID)
	capturedAt := fixture.now.UTC()
	retryAt := capturedAt.Add(75 * time.Second)
	reader := executionHealthReaderFunc(func(_ context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
		assertExecutionHealthTargets(t, targets, fixture.tenantID, channelID, credentialID)
		return providerhealth.NewSnapshot(capturedAt, "health-integration-credential-cooldown", targets, []providerhealth.State{{
			Target:              providerhealth.CredentialTarget(fixture.tenantID, channelID, credentialID),
			LastSequence:        42,
			ConsecutiveFailures: 1,
			CooldownUntil:       retryAt,
			Signal:              providerhealth.SignalRateLimited,
			UpdatedAt:           capturedAt.Add(-time.Second),
		}})
	})
	repository := newHealthAwareExecutionRepository(t, fixture, reader)
	before := readExecutionPreparationState(t, fixture)

	_, err := repository.Prepare(context.Background(), execution.PrepareRequest{
		Work:                              fixture.work,
		AttemptID:                         ulid.Make().String(),
		JobEventID:                        ulid.Make().String(),
		AttemptEventID:                    ulid.Make().String(),
		CapabilityRejectionJobEventID:     ulid.Make().String(),
		CapabilityRejectionAttemptEventID: ulid.Make().String(),
		OutboxID:                          ulid.Make().String(),
		Now:                               fixture.now,
	})
	if err == nil || !errors.Is(err, execution.ErrRoutesCooling) {
		t.Fatalf("Prepare() error = %v, want ErrRoutesCooling", err)
	}
	wantRetryAt, ok := execution.RouteCooldownRetryAt(err)
	if !ok || !wantRetryAt.Equal(retryAt) {
		t.Fatalf("Prepare() retry deadline = %v, want %v", wantRetryAt, retryAt)
	}

	after := readExecutionPreparationState(t, fixture)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("cooling Prepare mutated execution state:\nbefore: %+v\nafter:  %+v", before, after)
	}
}

// TestPostgresPrepareRefreshesHealthWhenRoutingChangesAfterCapture verifies
// that a route/credential published between the initial health read and the
// locked Attempt selection is retried with a fresh bounded snapshot. The
// first reader result intentionally omits the Credential target, which makes
// the routing module return ErrSnapshotStale; the second result covers the
// current candidates and preparation succeeds.
func TestPostgresPrepareRefreshesHealthWhenRoutingChangesAfterCapture(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	channelID := executionFixtureRouteChannel(t, fixture, 0)
	capturedAt := fixture.now.UTC()
	var reads int
	reader := executionHealthReaderFunc(func(_ context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
		reads++
		if reads == 1 {
			return providerhealth.NewSnapshot(capturedAt, "health-refresh-first", []providerhealth.Target{
				providerhealth.ChannelTarget(fixture.tenantID, channelID),
			}, nil)
		}
		return providerhealth.NewSnapshot(capturedAt.Add(time.Millisecond), "health-refresh-second", targets, nil)
	})
	repository := newHealthAwareExecutionRepository(t, fixture, reader)
	plan, err := repository.Prepare(context.Background(), execution.PrepareRequest{
		Work:                              fixture.work,
		AttemptID:                         ulid.Make().String(),
		JobEventID:                        ulid.Make().String(),
		AttemptEventID:                    ulid.Make().String(),
		CapabilityRejectionJobEventID:     ulid.Make().String(),
		CapabilityRejectionAttemptEventID: ulid.Make().String(),
		OutboxID:                          ulid.Make().String(),
		Now:                               fixture.now,
	})
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.Action != execution.PlanSubmit || plan.Attempt == nil {
		t.Fatalf("Prepare() plan = %+v, want Submit with Attempt", plan)
	}
	if reads != 2 {
		t.Fatalf("Provider Health reads = %d, want one refresh after the stale snapshot", reads)
	}
}

type executionHealthReaderFunc func(context.Context, []providerhealth.Target) (providerhealth.Snapshot, error)

func (reader executionHealthReaderFunc) Read(ctx context.Context, targets []providerhealth.Target) (providerhealth.Snapshot, error) {
	return reader(ctx, targets)
}

func newHealthAwareExecutionRepository(t *testing.T, fixture executionIntegrationFixture, reader providerhealth.Reader) *ExecutionRepository {
	t.Helper()
	repository, err := NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
		ProviderHealth:   reader,
	})
	if err != nil {
		t.Fatalf("New health-aware ExecutionRepository() error = %v", err)
	}
	return repository
}

func executionFixtureRouteCredential(t *testing.T, fixture executionIntegrationFixture, channelID string) string {
	t.Helper()
	var credentialID string
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT id
		FROM provider_credentials
		WHERE tenant_id = $1 AND channel_id = $2
		ORDER BY priority, weight DESC, id
		LIMIT 1`, fixture.tenantID, channelID).Scan(&credentialID); err != nil {
		t.Fatalf("load route credential: %v", err)
	}
	return credentialID
}

func assertExecutionHealthTargets(t *testing.T, targets []providerhealth.Target, tenantID, channelID, credentialID string) {
	t.Helper()
	want := map[providerhealth.Target]struct{}{
		providerhealth.ChannelTarget(tenantID, channelID):                  {},
		providerhealth.CredentialTarget(tenantID, channelID, credentialID): {},
	}
	if len(targets) != len(want) {
		t.Fatalf("Provider Health targets = %+v, want %d targets", targets, len(want))
	}
	for _, target := range targets {
		if _, ok := want[target]; !ok {
			t.Fatalf("unexpected Provider Health target = %+v", target)
		}
		delete(want, target)
	}
	if len(want) != 0 {
		t.Fatalf("Provider Health targets missing = %+v", want)
	}
}

type executionPreparationState struct {
	Status        string
	Version       int64
	Attempts      int
	AttemptEvents int
	JobEvents     int
	Outbox        int
}

func readExecutionPreparationState(t *testing.T, fixture executionIntegrationFixture) executionPreparationState {
	t.Helper()
	var state executionPreparationState
	if err := fixture.pool.QueryRow(context.Background(), `
		SELECT
			j.status,
			j.version,
			(SELECT count(*) FROM attempts WHERE tenant_id = j.tenant_id AND job_id = j.id),
			(SELECT count(*) FROM attempt_events WHERE tenant_id = j.tenant_id AND job_id = j.id),
			(SELECT count(*) FROM job_events WHERE tenant_id = j.tenant_id AND job_id = j.id),
			(SELECT count(*) FROM outbox_events WHERE tenant_id = j.tenant_id AND aggregate_id = j.id)
		FROM jobs AS j
		WHERE j.tenant_id = $1 AND j.id = $2`, fixture.tenantID, fixture.jobID).
		Scan(&state.Status, &state.Version, &state.Attempts, &state.AttemptEvents, &state.JobEvents, &state.Outbox); err != nil {
		t.Fatalf("read execution preparation state: %v", err)
	}
	return state
}

var _ providerhealth.Reader = executionHealthReaderFunc(nil)
