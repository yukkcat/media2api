package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/intake"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/routing"
)

// Prepare and its route-planning helpers capture and freeze one execution
// attempt while preserving the bounded health-snapshot refresh behavior.
func (repository *ExecutionRepository) Prepare(ctx context.Context, request execution.PrepareRequest) (execution.Plan, error) {
	if err := request.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("invalid execution preparation: %w", err)
	}
	health, capacity, err := repository.captureAttemptCreationState(ctx, repository.queries, request)
	if err != nil {
		return execution.Plan{}, err
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return execution.Plan{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	row, err := queries.LockExecutionJob(ctx, postgresdb.LockExecutionJobParams{
		TenantID: request.Work.TenantID,
		JobID:    request.Work.JobID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrWorkSuperseded
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("lock execution Job", err)
	}
	snapshot, err := decodeExecutionJob(row)
	if err != nil {
		return execution.Plan{}, err
	}
	if snapshot.Version > request.Work.JobVersion {
		return execution.Plan{}, execution.ErrWorkSuperseded
	}
	if snapshot.Version < request.Work.JobVersion {
		return execution.Plan{}, fmt.Errorf("PostgreSQL Job version %d is behind Work Item version %d", snapshot.Version, request.Work.JobVersion)
	}
	if snapshot.Status.IsTerminal() {
		if err := tx.Commit(ctx); err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("commit consumed execution work", err)
		}
		return execution.Plan{Action: execution.PlanConsumed, Priority: request.Work.Priority, Job: snapshot}, nil
	}

	latest, latestErr := queries.GetLatestExecutionAttempt(ctx, postgresdb.GetLatestExecutionAttemptParams{
		TenantID: request.Work.TenantID,
		JobID:    request.Work.JobID,
	})
	if snapshot.Status == job.StatusQueued {
		if latestErr == nil {
			return execution.Plan{}, fmt.Errorf("queued Job already has Attempt %q", latest.ID)
		}
		if !errors.Is(latestErr, pgx.ErrNoRows) {
			return execution.Plan{}, translateExecutionDatabaseError("inspect latest execution Attempt", latestErr)
		}
		plan, err := repository.createAttemptWithHealthRetry(ctx, queries, request, snapshot, 1, "", "", "", health, capacity)
		if err != nil {
			return execution.Plan{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("commit execution preparation", err)
		}
		return plan, nil
	}
	if errors.Is(latestErr, pgx.ErrNoRows) {
		return execution.Plan{}, fmt.Errorf("non-queued Job %q has no Attempt", snapshot.ID)
	}
	if latestErr != nil {
		return execution.Plan{}, translateExecutionDatabaseError("load latest execution Attempt", latestErr)
	}
	attemptSnapshot, err := decodeExecutionAttempt(latest)
	if err != nil {
		return execution.Plan{}, err
	}
	if snapshot.Status == job.StatusRunning && attemptSnapshot.Status == attempt.StatusSucceeded &&
		attemptSnapshot.Route.ProcessingPolicy.Media.LocalImageTotal > 0 {
		prevFinals := max(1, completionFinalImages(latest.Completion))
		if attemptSnapshot.Route.ProcessingPolicy.Media.LocalImageIndex-1+prevFinals < attemptSnapshot.Route.ProcessingPolicy.Media.LocalImageTotal {
			plan, err := prepareNextLocalImage(ctx, queries, request, snapshot, attemptSnapshot, prevFinals)
			if err != nil {
				return execution.Plan{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return execution.Plan{}, translateExecutionDatabaseError("commit next local image", err)
			}
			return plan, nil
		}
	}
	if snapshot.Status == job.StatusRetryWait && attemptSnapshot.Status == attempt.StatusRetryableFailed {
		if !attemptSnapshot.NextActionAt.IsZero() && request.Now.Before(attemptSnapshot.NextActionAt) {
			plan := execution.Plan{Action: execution.PlanWait, Priority: request.Work.Priority, Job: snapshot, Attempt: &attemptSnapshot}
			if err := tx.Commit(ctx); err != nil {
				return execution.Plan{}, translateExecutionDatabaseError("commit delayed execution preparation", err)
			}
			return plan, nil
		}
		retryChannelID := ""
		retryAvoidChannelID := ""
		retryPreferredChannelID := ""
		if attemptSnapshot.FailureRetry == provider.RetryNewAttemptRoute && snapshot.Request.TargetChannelID == "" {
			retryChannelID = attemptSnapshot.Route.ChannelID
		} else if attemptSnapshot.FailureRetry == provider.RetryNewAttemptAny && snapshot.Request.TargetChannelID == "" {
			switch snapshot.RetryRoutePreference {
			case "ORIGINAL_CHANNEL_FIRST":
				retryPreferredChannelID = attemptSnapshot.Route.ChannelID
			case "OTHER_CHANNELS_FIRST":
				retryAvoidChannelID = attemptSnapshot.Route.ChannelID
			}
		}
		plan, err := repository.createAttemptWithHealthRetry(ctx, queries, request, snapshot, attemptSnapshot.Sequence+1, retryChannelID, retryAvoidChannelID, retryPreferredChannelID, health, capacity)
		if err != nil {
			return execution.Plan{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("commit retry Attempt preparation", err)
		}
		return plan, nil
	}
	// A durable completion handoff owns the Attempt until Artifact transfer is
	// committed. Check only the states that can carry an active handoff so the
	// hot path for ordinary polling/submission does not pay for an extra query.
	activeHandoff := false
	if snapshot.Status == job.StatusStoringArtifacts || attemptSnapshot.Status == attempt.StatusCompletionPending {
		handoff, handoffErr := queries.GetActiveArtifactCompletionHandoff(ctx, postgresdb.GetActiveArtifactCompletionHandoffParams{
			TenantID: request.Work.TenantID,
			JobID:    request.Work.JobID,
		})
		if handoffErr == nil {
			if handoff.AttemptID != attemptSnapshot.ID {
				return execution.Plan{}, fmt.Errorf("active Artifact completion handoff belongs to Attempt %q, latest Attempt is %q", handoff.AttemptID, attemptSnapshot.ID)
			}
			activeHandoff = true
		} else if !errors.Is(handoffErr, pgx.ErrNoRows) {
			return execution.Plan{}, translateExecutionDatabaseError("inspect active Artifact completion handoff", handoffErr)
		}
	}
	action, err := execution.PlanActionFor(snapshot.Status, attemptSnapshot.Status)
	if err != nil {
		return execution.Plan{}, err
	}
	if activeHandoff {
		if !attemptSnapshot.NextActionAt.IsZero() && request.Now.Before(attemptSnapshot.NextActionAt) {
			action = execution.PlanWait
		} else {
			action = execution.PlanTransfer
		}
	} else if !attemptSnapshot.NextActionAt.IsZero() && request.Now.Before(attemptSnapshot.NextActionAt) {
		action = execution.PlanWait
	}
	// SUBMITTING can be canceled before its response is durably known. Without
	// a Remote Operation ID, a provider Cancel call would address an invented
	// operation, so recovery must establish the submission outcome first.
	if action == execution.PlanCancel && attemptSnapshot.RemoteOperationID == "" {
		action = execution.PlanReconcile
	}
	plan := execution.Plan{Action: action, Priority: request.Work.Priority, Job: snapshot, Attempt: &attemptSnapshot}
	if err := plan.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("stored execution plan is invalid: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("commit execution plan read", err)
	}
	return plan, nil
}

const maxAttemptHealthRefreshes = 2

// createAttemptWithHealthRetry closes the small admission race between the
// read-only Provider Health capture and the transaction's current routing
// candidates. A route or credential can be published after the initial
// capture; in that case SimulateWithHealth correctly returns ErrSnapshotStale
// rather than selecting without health evidence. Refreshing the bounded
// snapshot while the Job lock is held lets the same Work Item converge without
// treating a normal route update as a permanent execution failure. The retry
// is deliberately limited so a continuously changing route catalog still
// returns the stale error to the Worker for durable backoff.
func (repository *ExecutionRepository) createAttemptWithHealthRetry(
	ctx context.Context,
	queries *postgresdb.Queries,
	request execution.PrepareRequest,
	jobSnapshot execution.JobSnapshot,
	sequence int,
	retryChannelID string,
	retryAvoidChannelID string,
	retryPreferredChannelID string,
	health *providerhealth.Snapshot,
	capacity *routing.CapacitySnapshot,
) (execution.Plan, error) {
	for refresh := 0; ; refresh++ {
		plan, err := repository.createAttempt(ctx, queries, request, jobSnapshot, sequence, retryChannelID, retryAvoidChannelID, retryPreferredChannelID, health, capacity)
		if (!errors.Is(err, providerhealth.ErrSnapshotStale) && !errors.Is(err, routing.ErrCapacitySnapshotStale)) || refresh >= maxAttemptHealthRefreshes {
			return plan, err
		}
		refreshed, refreshedCapacity, refreshErr := repository.captureAttemptCreationState(ctx, queries, request)
		if refreshErr != nil {
			return execution.Plan{}, fmt.Errorf("refresh Provider Health Snapshot after routing change: %w", refreshErr)
		}
		if refreshed == nil && refreshedCapacity == nil {
			// The Job state should still require an Attempt while its row lock is
			// held. Keep the original stale error if the routing context changed
			// underneath this preparation instead of bypassing health checks.
			return execution.Plan{}, err
		}
		health = refreshed
		capacity = refreshedCapacity
	}
}

func (repository *ExecutionRepository) createAttempt(
	ctx context.Context,
	queries *postgresdb.Queries,
	request execution.PrepareRequest,
	jobSnapshot execution.JobSnapshot,
	sequence int,
	retryChannelID string,
	retryAvoidChannelID string,
	retryPreferredChannelID string,
	health *providerhealth.Snapshot,
	capacity *routing.CapacitySnapshot,
) (execution.Plan, error) {
	providerIdempotencyKey := "m2a-attempt-" + request.AttemptID
	var route execution.RouteSnapshot
	var exclusions []routing.Exclusion
	var rejectionIssue *provider.CapabilityIssue
	var err error
	// A safe retry of a local unit retains its frozen route and unit identity.
	// Only the Attempt/idempotency key changes; completed images are untouched.
	if sequence > 1 {
		previous, readErr := queries.GetLatestExecutionAttempt(ctx, postgresdb.GetLatestExecutionAttemptParams{
			TenantID: jobSnapshot.TenantID, JobID: jobSnapshot.ID,
		})
		if readErr != nil {
			return execution.Plan{}, translateExecutionDatabaseError("load local image retry", readErr)
		}
		prior, decodeErr := decodeExecutionAttempt(previous)
		if decodeErr != nil {
			return execution.Plan{}, decodeErr
		}
		if prior.Route.ProcessingPolicy.Media.LocalImageTotal > 0 {
			route = prior.Route
		}
	}
	if route.ChannelID == "" {
		route, exclusions, rejectionIssue, err = repository.planExecutionRouteCandidates(
			ctx, queries, jobSnapshot, request.AttemptID, retryChannelID,
			retryAvoidChannelID, retryPreferredChannelID, health, capacity,
		)
		if err != nil {
			return execution.Plan{}, err
		}
	}
	if err := lockNewAttemptProviderTemplateRoute(ctx, queries, route); err != nil {
		return execution.Plan{}, err
	}
	if !jobSnapshot.RetryPolicyFrozen {
		// New Jobs freeze the immutable Model Revision policy before their first
		// Submit. Historical unfrozen Jobs retain their previous unlimited policy.
		policy, err := queries.GetExecutionRetryPolicy(ctx)
		if err != nil {
			return execution.Plan{}, translateExecutionDatabaseError("load system retry and cooldown settings", err)
		}
		retryLimit := int(policy.RetryMaxRetries)
		if err := freezeExecutionRetryPolicy(ctx, queries, &jobSnapshot, policy.RetryEnabled, &retryLimit, policy.RetryStatusCodes, policy.RetryRoutePreference, policy.CooldownEnabled, policy.CooldownStatusCodes, int(policy.CooldownSeconds)); err != nil {
			return execution.Plan{}, err
		}
	}
	var imageRuleSnapshot []byte
	if route.ImageRules != nil {
		imageRuleSnapshot, err = json.Marshal(route.ImageRules)
		if err != nil {
			return execution.Plan{}, err
		}
	}
	responseRuleSnapshot, err := json.Marshal(route.ResponseRules)
	if err != nil {
		return execution.Plan{}, err
	}
	processingPolicySnapshot, err := json.Marshal(route.ProcessingPolicy)
	if err != nil {
		return execution.Plan{}, err
	}
	inserted, err := queries.InsertExecutionAttempt(ctx, postgresdb.InsertExecutionAttemptParams{
		ProcessingPolicySnapshot: processingPolicySnapshot,
		ImageRuleSnapshot:        imageRuleSnapshot,
		ResponseRuleSnapshot:     responseRuleSnapshot,
		ID:                       request.AttemptID,
		TenantID:                 jobSnapshot.TenantID,
		JobID:                    jobSnapshot.ID,
		Sequence:                 int32(sequence),
		Status:                   string(attempt.StatusCreated),
		Version:                  1,
		ChannelID:                route.ChannelID,
		CredentialID:             route.CredentialID,
		Protocol:                 route.Protocol,
		UpstreamModelID:          route.UpstreamModelID,
		AdapterRevision:          route.AdapterRevision,
		TemplateRevision:         route.TemplateRevision,

		MaxChannelRemoteOperations: int32(route.MaxChannelRemoteOperations),

		ProviderIdempotencyKey: providerIdempotencyKey,
		NextActionAt:           timestamptz(request.Now),
		CreatedAt:              timestamptz(request.Now),
		UpdatedAt:              timestamptz(request.Now),
	})
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert execution Attempt", err)
	}
	if inserted != 1 {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err := jobSnapshot.Status.ValidateTransition(job.StatusRunning); err != nil {
		return execution.Plan{}, err
	}
	jobRow, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(job.StatusRunning),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        jobSnapshot.TenantID,
		JobID:           jobSnapshot.ID,
		ExpectedVersion: int64(jobSnapshot.Version),
		ExpectedStatus:  string(jobSnapshot.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("transition Job to RUNNING", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         request.JobEventID,
		TenantID:   jobSnapshot.TenantID,
		JobID:      jobSnapshot.ID,
		JobVersion: jobRow.Version,
		Type:       "JOB_EXECUTION_STARTED",
		OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert execution Job event", err)
	}
	createdEventPayload, err := encodeAttemptCreatedEvent(exclusions)
	if err != nil {
		return execution.Plan{}, err
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             request.AttemptEventID,
		TenantID:       jobSnapshot.TenantID,
		JobID:          jobSnapshot.ID,
		AttemptID:      request.AttemptID,
		AttemptVersion: 1,
		Type:           "ATTEMPT_CREATED",
		Payload:        createdEventPayload,
		OccurredAt:     timestamptz(request.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert Attempt creation event", err)
	}
	jobSnapshot.Status = job.Status(jobRow.Status)
	jobSnapshot.Version = uint64(jobRow.Version)
	jobSnapshot.UpdatedAt = jobRow.UpdatedAt.Time.UTC()
	attemptSnapshot := execution.AttemptSnapshot{
		ID:                     request.AttemptID,
		JobID:                  jobSnapshot.ID,
		Sequence:               sequence,
		Status:                 attempt.StatusCreated,
		Version:                1,
		Route:                  route,
		ProviderIdempotencyKey: providerIdempotencyKey,
		NextActionAt:           request.Now.UTC(),
		CreatedAt:              request.Now.UTC(),
		UpdatedAt:              request.Now.UTC(),
	}
	if rejectionIssue != nil {
		return repository.finishPreparedCapabilityRejection(
			ctx,
			queries,
			request,
			jobSnapshot,
			attemptSnapshot,
			*rejectionIssue,
			exclusions,
		)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 request.OutboxID,
		TenantID:           jobSnapshot.TenantID,
		JobID:              jobSnapshot.ID,
		JobVersion:         uint64(jobRow.Version),
		SchedulingDomainID: jobSnapshot.SchedulingDomainID,
		Priority:           request.Work.Priority,
		AvailableAt:        request.Now,
		CreatedAt:          request.Now,
	}); err != nil {
		return execution.Plan{}, err
	}
	plan := execution.Plan{Action: execution.PlanSubmit, Priority: request.Work.Priority, Job: jobSnapshot, Attempt: &attemptSnapshot}
	if err := plan.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("created execution plan is invalid: %w", err)
	}
	return plan, nil
}

// lockNewAttemptProviderTemplateRoute serializes a new CUSTOM Attempt with
// Provider Template retirement. A retired Template remains resolvable for
// existing frozen Attempts, but must never become the Route Snapshot of a new
// Attempt after retirement commits.
func lockNewAttemptProviderTemplateRoute(
	ctx context.Context,
	queries *postgresdb.Queries,
	route execution.RouteSnapshot,
) error {
	if route.Protocol != "CUSTOM" {
		return nil
	}
	// Trusted code Providers are startup-registered and do not have a
	// declarative protocol_templates row. Their reserved plugin/ identity is
	// validated by the database route trigger and the immutable process catalog.
	if providerbuiltin.IsTrustedRevision(route.Protocol, route.AdapterRevision, route.TemplateRevision) {
		return nil
	}
	if strings.TrimSpace(route.TemplateRevision) == "" {
		return execution.ErrRouteUnavailable
	}
	stored, err := queries.LockProtocolTemplateRevision(ctx, postgresdb.LockProtocolTemplateRevisionParams{
		Revision: route.TemplateRevision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.ErrRouteUnavailable
	}
	if err != nil {
		return translateExecutionDatabaseError("lock selected Provider Template revision", err)
	}
	if stored.Revision != route.TemplateRevision || stored.Protocol != route.Protocol ||
		stored.AdapterRevision != route.AdapterRevision || stored.Status != "PUBLISHED" {
		return execution.ErrRouteUnavailable
	}
	return nil
}

// planExecutionRouteCandidates performs the only route selection used during
// Attempt preparation. The read-only Routing Module is also the operator route
// simulator, so execution and diagnosis cannot drift to different policies.
func (repository *ExecutionRepository) planExecutionRouteCandidates(
	ctx context.Context,
	queries *postgresdb.Queries,
	jobSnapshot execution.JobSnapshot,
	attemptID string,
	retryChannelID string,
	retryAvoidChannelID string,
	retryPreferredChannelID string,
	health *providerhealth.Snapshot,
	capacity *routing.CapacitySnapshot,
) (execution.RouteSnapshot, []routing.Exclusion, *provider.CapabilityIssue, error) {
	request := routing.SimulationRequest{
		Capacity:           capacity,
		DownstreamProtocol: jobSnapshot.ClientProtocol,
		FallbackDelivery:   intake.Delivery(jobSnapshot.Delivery),
		TenantID:           jobSnapshot.TenantID,
		ModelRevisionID:    jobSnapshot.ModelRevisionID,
		SelectionSeed:      attemptID,
		AvoidChannelID:     retryAvoidChannelID,
		PreferredChannelID: retryPreferredChannelID,
		Request:            jobSnapshot.Request,
	}
	if request.Request.TargetChannelID == "" {
		request.Request.TargetChannelID = retryChannelID
	}
	var simulation routing.Simulation
	var err error
	if health == nil {
		simulation, err = repository.routingModule.Simulate(ctx, newRoutingRepository(queries), request)
	} else {
		simulation, err = repository.routingModule.SimulateWithHealth(ctx, newRoutingRepository(queries), request, *health)
	}
	if err != nil {
		return execution.RouteSnapshot{}, nil, nil, err
	}
	if simulation.Outcome == routing.SimulationUnavailable || simulation.Route == nil {
		if !simulation.RetryAt.IsZero() {
			return execution.RouteSnapshot{}, nil, nil, execution.NewRouteCooldownError(simulation.RetryAt)
		}
		return execution.RouteSnapshot{}, nil, nil, execution.ErrRouteUnavailable
	}
	return *simulation.Route, simulation.Exclusions, simulation.RejectionIssue, nil
}

func (repository *ExecutionRepository) captureAttemptCreationState(
	ctx context.Context,
	queries *postgresdb.Queries,
	request execution.PrepareRequest,
) (*providerhealth.Snapshot, *routing.CapacitySnapshot, error) {
	if repository.providerHealth == nil && repository.capacityReader == nil {
		return nil, nil, nil
	}
	if queries == nil {
		return nil, nil, fmt.Errorf("PostgreSQL queries are required for Provider Health capture")
	}
	row, err := queries.GetAttemptCreationRoutingContext(ctx, postgresdb.GetAttemptCreationRoutingContextParams{
		TenantID:           request.Work.TenantID,
		JobID:              request.Work.JobID,
		ExpectedJobVersion: int64(request.Work.JobVersion),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, translateExecutionDatabaseError("read Attempt creation routing context", err)
	}
	needsAttempt := row.Status == string(job.StatusQueued) && row.LatestAttemptStatus == ""
	if row.Status == string(job.StatusRetryWait) && row.LatestAttemptStatus == string(attempt.StatusRetryableFailed) &&
		row.LatestAttemptNextActionAt.Valid && !request.Now.Before(row.LatestAttemptNextActionAt.Time) {
		needsAttempt = true
	}
	if !needsAttempt {
		return nil, nil, nil
	}
	canonical, err := decodeCanonicalRequest(row.CanonicalRequest, row.RequestID)
	if err != nil {
		return nil, nil, fmt.Errorf("decode Attempt creation Canonical Request: %w", err)
	}
	simulationRequest := routing.SimulationRequest{TenantID: row.TenantID, ModelRevisionID: row.ModelRevisionID, SelectionSeed: request.AttemptID, Request: canonical}
	var health *providerhealth.Snapshot
	if repository.providerHealth != nil {
		snapshot, err := repository.routingModule.CaptureHealth(ctx, newRoutingRepository(queries), repository.providerHealth, simulationRequest)
		if err != nil {
			return nil, nil, err
		}
		health = &snapshot
	}
	var capacity *routing.CapacitySnapshot
	if repository.capacityReader != nil {
		capacity, err = repository.routingModule.CaptureCapacity(ctx, newRoutingRepository(queries), repository.capacityReader, row.SchedulingDomainID, simulationRequest)
		if err != nil {
			return nil, nil, err
		}
	}
	return health, capacity, nil
}

// finishPreparedCapabilityRejection completes the local rejection path after
// the CREATED Attempt and RUNNING Job have been inserted in this Prepare
// transaction. It intentionally acquires no remote permits and emits only a
// durable FINALIZE scheduling intent.
func (repository *ExecutionRepository) finishPreparedCapabilityRejection(
	ctx context.Context,
	queries *postgresdb.Queries,
	request execution.PrepareRequest,
	jobSnapshot execution.JobSnapshot,
	attemptSnapshot execution.AttemptSnapshot,
	issue provider.CapabilityIssue,
	exclusions []routing.Exclusion,
) (execution.Plan, error) {
	if request.CapabilityRejectionJobEventID == "" || request.CapabilityRejectionAttemptEventID == "" {
		return execution.Plan{}, fmt.Errorf("capability rejection event identities are required")
	}
	if err := issue.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("capability rejection issue: %w", err)
	}
	if err := attemptSnapshot.Status.ValidateTransition(attempt.StatusRejected); err != nil {
		return execution.Plan{}, err
	}
	if err := jobSnapshot.Status.ValidateTransition(job.StatusFinalizing); err != nil {
		return execution.Plan{}, err
	}
	failure, eventPayload, err := encodeCapabilityRejectionEvidence(issue, exclusions)
	if err != nil {
		return execution.Plan{}, err
	}
	attemptTransition, err := queries.TransitionExecutionAttempt(ctx, postgresdb.TransitionExecutionAttemptParams{
		NextStatus:      string(attempt.StatusRejected),
		Failure:         failure,
		NextActionAt:    timestamptz(request.Now),
		TerminalAt:      timestamptz(request.Now),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        jobSnapshot.TenantID,
		JobID:           jobSnapshot.ID,
		AttemptID:       attemptSnapshot.ID,
		ExpectedVersion: int64(attemptSnapshot.Version),
		ExpectedStatus:  string(attemptSnapshot.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("persist prepared capability rejection", err)
	}
	jobTransition, err := queries.TransitionExecutionJob(ctx, postgresdb.TransitionExecutionJobParams{
		NextStatus:      string(job.StatusFinalizing),
		NextActionAt:    timestamptz(request.Now),
		UpdatedAt:       timestamptz(request.Now),
		TenantID:        jobSnapshot.TenantID,
		JobID:           jobSnapshot.ID,
		ExpectedVersion: int64(jobSnapshot.Version),
		ExpectedStatus:  string(jobSnapshot.Status),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return execution.Plan{}, execution.ErrStateConflict
	}
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("transition Job after prepared capability rejection", err)
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID:             request.CapabilityRejectionAttemptEventID,
		TenantID:       jobSnapshot.TenantID,
		JobID:          jobSnapshot.ID,
		AttemptID:      attemptSnapshot.ID,
		AttemptVersion: attemptTransition.Version,
		Type:           "ATTEMPT_REJECTED",
		Payload:        eventPayload,
		OccurredAt:     timestamptz(request.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert prepared capability rejection Attempt event", err)
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         request.CapabilityRejectionJobEventID,
		TenantID:   jobSnapshot.TenantID,
		JobID:      jobSnapshot.ID,
		JobVersion: jobTransition.Version,
		Type:       "JOB_FINALIZING",
		OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert prepared capability rejection Job event", err)
	}
	if err := insertExecutionOutbox(ctx, queries, executionOutbox{
		ID:                 request.OutboxID,
		TenantID:           jobSnapshot.TenantID,
		JobID:              jobSnapshot.ID,
		JobVersion:         uint64(jobTransition.Version),
		SchedulingDomainID: jobSnapshot.SchedulingDomainID,
		Priority:           request.Work.Priority,
		AvailableAt:        request.Now,
		CreatedAt:          request.Now,
	}); err != nil {
		return execution.Plan{}, err
	}
	jobSnapshot.Status = job.StatusFinalizing
	jobSnapshot.Version = uint64(jobTransition.Version)
	jobSnapshot.UpdatedAt = jobTransition.UpdatedAt.Time.UTC()
	attemptSnapshot.Status = attempt.StatusRejected
	attemptSnapshot.Version = uint64(attemptTransition.Version)
	attemptSnapshot.NextActionAt = request.Now.UTC()
	attemptSnapshot.TerminalAt = request.Now.UTC()
	attemptSnapshot.UpdatedAt = request.Now.UTC()
	plan := execution.Plan{
		Action:   execution.PlanFinalize,
		Priority: request.Work.Priority,
		Job:      jobSnapshot,
		Attempt:  &attemptSnapshot,
	}
	if err := plan.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("prepared capability rejection plan is invalid: %w", err)
	}
	return plan, nil
}
