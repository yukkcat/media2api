package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/execution"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// The previous unit and its artifacts are already committed. The Job lock
// fences this insert, and the persisted CREATED Attempt is the next unit's
// sole authorization candidate after any worker crash.
func prepareNextLocalImage(ctx context.Context, queries *postgresdb.Queries, request execution.PrepareRequest, snapshot execution.JobSnapshot, previous execution.AttemptSnapshot, previousFinals int) (execution.Plan, error) {
	if snapshot.CancelRequested {
		return execution.Plan{}, execution.ErrStateConflict
	}
	route := previous.Route
	route.ProcessingPolicy = route.ProcessingPolicy.Clone()
	route.ProcessingPolicy.Media.LocalImageIndex += max(1, previousFinals)
	policy, err := json.Marshal(route.ProcessingPolicy)
	if err != nil {
		return execution.Plan{}, err
	}
	responses, err := json.Marshal(route.ResponseRules)
	if err != nil {
		return execution.Plan{}, err
	}
	var rules []byte
	if route.ImageRules != nil {
		rules, err = json.Marshal(route.ImageRules)
		if err != nil {
			return execution.Plan{}, err
		}
	}
	key := "m2a-attempt-" + request.AttemptID
	inserted, err := queries.InsertExecutionAttempt(ctx, postgresdb.InsertExecutionAttemptParams{
		ProcessingPolicySnapshot: policy, ImageRuleSnapshot: rules, ResponseRuleSnapshot: responses,
		ID: request.AttemptID, TenantID: snapshot.TenantID, JobID: snapshot.ID, Sequence: int32(previous.Sequence + 1),
		Status: string(attempt.StatusCreated), Version: 1, ChannelID: route.ChannelID, CredentialID: route.CredentialID,
		Protocol: route.Protocol, UpstreamModelID: route.UpstreamModelID, AdapterRevision: route.AdapterRevision,
		TemplateRevision: route.TemplateRevision, MaxChannelRemoteOperations: int32(route.MaxChannelRemoteOperations),
		ProviderIdempotencyKey: key, NextActionAt: timestamptz(request.Now), CreatedAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now),
	})
	if err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("insert local image unit", err)
	}
	if inserted != 1 {
		return execution.Plan{}, execution.ErrStateConflict
	}
	payload, err := json.Marshal(map[string]int{"local_image_index": route.ProcessingPolicy.Media.LocalImageIndex, "local_image_total": route.ProcessingPolicy.Media.LocalImageTotal})
	if err != nil {
		return execution.Plan{}, err
	}
	if err := queries.InsertExecutionAttemptEvent(ctx, postgresdb.InsertExecutionAttemptEventParams{
		ID: request.AttemptEventID, TenantID: snapshot.TenantID, JobID: snapshot.ID, AttemptID: request.AttemptID,
		AttemptVersion: 1, Type: "ATTEMPT_CREATED", Payload: payload, OccurredAt: timestamptz(request.Now),
	}); err != nil {
		return execution.Plan{}, translateExecutionDatabaseError("record local image unit", err)
	}
	current := execution.AttemptSnapshot{
		ID: request.AttemptID, JobID: snapshot.ID, Sequence: previous.Sequence + 1, Status: attempt.StatusCreated,
		Version: 1, Route: route, ProviderIdempotencyKey: key, NextActionAt: request.Now.UTC(),
		CreatedAt: request.Now.UTC(), UpdatedAt: request.Now.UTC(),
	}
	plan := execution.Plan{Action: execution.PlanSubmit, Priority: request.Work.Priority, Job: snapshot, Attempt: &current}
	if err := plan.Validate(); err != nil {
		return execution.Plan{}, fmt.Errorf("invalid local image unit: %w", err)
	}
	return plan, nil
}
