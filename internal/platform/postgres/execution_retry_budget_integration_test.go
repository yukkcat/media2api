package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/retrypolicy"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestPostgresSubmitRetryBudgetSameAttemptSurvivesRestart(t *testing.T) {
	for _, limit := range []int{0, 1, 2} {
		t.Run(string(rune('0'+limit)), func(t *testing.T) {
			f := newExecutionIntegrationFixture(t)
			setRetryBudgetPolicy(t, f, limit)
			plan := prepareRetryBudgetPlan(t, f, f.now)
			id := plan.Attempt.ID
			executor := &providerfake.Executor{Submission: budgetAmbiguous(), Reconciliation: budgetNotAccepted()}
			permits := newIntegrationPermitStore()
			for call := 0; call <= limit; call++ {
				now := f.now.Add(time.Duration(call) * 2 * time.Minute)
				module := retryBudgetModule(t, f, now)
				submitted, err := module.Submit(t.Context(), plan, executor, permits)
				if err != nil {
					t.Fatal(err)
				}
				if submitted.Persistent.Plan.Job.SubmitCount != int64(call+1) {
					t.Fatalf("counter = %d", submitted.Persistent.Plan.Job.SubmitCount)
				}
				// Reload after submission; only explicit non-acceptance can permit
				// this uncertain request to use the remaining same-Attempt budget.
				plan = prepareRetryBudgetPlan(t, f, now.Add(time.Minute))
				if plan.Action != execution.PlanReconcile {
					t.Fatalf("uncertain submission plan = %+v", plan)
				}
				result, err := retryBudgetModule(t, f, now.Add(time.Minute)).Reconcile(t.Context(), plan, executor, permits)
				if err != nil {
					t.Fatal(err)
				}
				if call == limit {
					if result.Persistent.Plan.Action != execution.PlanFinalize || result.Persistent.Plan.Attempt.Status != attempt.StatusRejected {
						t.Fatalf("exhausted plan = %+v", result.Persistent.Plan)
					}
				} else {
					if result.Persistent.Plan.Job.Status != job.StatusRetryWait {
						t.Fatalf("first safe failure did not retry: %+v", result.Persistent)
					}
					plan = prepareRetryBudgetPlan(t, f, now.Add(2*time.Minute))
					if plan.Attempt.ID != id || plan.Attempt.Sequence != 1 {
						t.Fatal("proven non-acceptance created another Attempt")
					}
				}
			}
			if executor.SubmissionCount() != limit+1 {
				t.Fatalf("calls = %d", executor.SubmissionCount())
			}
			assertRetryBudgetCount(t, f, int64(limit+1))
		})
	}
}

func TestPostgresSubmitRetryBudgetCrossChannelKeepsFirstLimit(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	limit := 1
	setRetryBudgetPolicy(t, f, limit)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	firstChannel := plan.Attempt.Route.ChannelID
	executor := &providerfake.Executor{Submission: budgetRejected()}
	permits := newIntegrationPermitStore()
	first, err := f.module.Submit(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if first.Persistent.Plan.Attempt.Status != attempt.StatusRetryableFailed {
		t.Fatal("expected new-Attempt retry")
	}
	channel := addRetryFallbackChannel(t, f, plan.Job.ModelRevisionID)
	plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
	if plan.Attempt.Route.ChannelID != channel || plan.Attempt.Route.ChannelID == firstChannel || plan.Attempt.Sequence != 2 || plan.Job.RetryLimit == nil || *plan.Job.RetryLimit != 1 {
		t.Fatalf("budget changed with fallback route: %+v", plan)
	}
	second, err := retryBudgetModule(t, f, f.now.Add(time.Minute)).Submit(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if second.Persistent.Plan.Action != execution.PlanFinalize {
		t.Fatalf("budget did not stop fallback: %+v", second.Persistent)
	}
	assertRetryBudgetCount(t, f, 2)
}

func TestPostgresSubmitRetryScopeKeepsFailedChannel(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	limit := 2
	setRetryBudgetPolicy(t, f, limit)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	firstChannel := plan.Attempt.Route.ChannelID
	executor := &providerfake.Executor{Submission: budgetRejectedWithScope(provider.RetryNewAttemptRoute)}
	if _, err := f.module.Submit(t.Context(), plan, executor, newIntegrationPermitStore()); err != nil {
		t.Fatal(err)
	}
	addRetryFallbackChannel(t, f, plan.Job.ModelRevisionID)

	plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
	if plan.Attempt.Sequence != 2 || plan.Attempt.Route.ChannelID != firstChannel {
		t.Fatalf("same-route retry selected channel %q, want %q", plan.Attempt.Route.ChannelID, firstChannel)
	}
}

func TestPostgresSubmitRetryAnyPrefersAnotherChannelWithoutHealthProjection(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	limit := 2
	setRetryBudgetPolicy(t, f, limit)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	failedChannel := plan.Attempt.Route.ChannelID
	executor := &providerfake.Executor{Submission: budgetRejectedWithScope(provider.RetryNewAttemptAny)}
	if _, err := f.module.Submit(t.Context(), plan, executor, newIntegrationPermitStore()); err != nil {
		t.Fatal(err)
	}
	fallback := addRetryFallbackChannel(t, f, plan.Job.ModelRevisionID)

	plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
	if plan.Attempt.Sequence != 2 || plan.Attempt.Route.ChannelID != fallback || plan.Attempt.Route.ChannelID == failedChannel {
		t.Fatalf("cross-route retry did not prefer the other Channel: %+v", plan.Attempt.Route)
	}
}

func TestPostgresSubmitRetryPolicyIsIndependentOfChannelPolicy(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	policy := retrypolicy.Default()
	policy.MaxRetries = 2
	setRetryPolicy(t, f, policy)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	firstChannel := plan.Attempt.Route.ChannelID
	if !plan.Job.RetryEnabled || plan.Job.RetryLimit == nil || *plan.Job.RetryLimit != policy.MaxRetries || plan.Job.RetryStatusCodes != policy.StatusCodes {
		t.Fatalf("Model retry policy was not frozen: %+v", plan.Job)
	}
	executor := &providerfake.Executor{Submission: budgetRejected()}
	permits := newIntegrationPermitStore()
	if _, err := f.module.Submit(t.Context(), plan, executor, permits); err != nil {
		t.Fatal(err)
	}
	fallback := addRetryFallbackChannel(t, f, plan.Job.ModelRevisionID)
	if _, err := f.pool.Exec(t.Context(), `UPDATE channels SET status='DISABLED' WHERE id=$1`, firstChannel); err != nil {
		t.Fatal(err)
	}
	plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
	if plan.Attempt.Route.ChannelID != fallback || !plan.Job.RetryEnabled || plan.Job.RetryLimit == nil || *plan.Job.RetryLimit != policy.MaxRetries || plan.Job.RetryStatusCodes != policy.StatusCodes {
		t.Fatalf("fallback Channel changed the frozen Model policy: %+v", plan)
	}
	second, err := retryBudgetModule(t, f, f.now.Add(time.Minute)).Submit(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if second.Persistent.Plan.Job.Status != job.StatusRetryWait {
		t.Fatalf("fallback Channel disabled the frozen Job retries: %+v", second.Persistent.Plan)
	}
	assertRetryBudgetCount(t, f, 2)
}

func TestPostgresSubmitRetryDisabledOnFirstChannel(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	policy := retrypolicy.Default()
	policy.Enabled = false
	setRetryPolicy(t, f, policy)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	if plan.Job.RetryEnabled {
		t.Fatal("disabled first-Channel retry policy was enabled in the Job snapshot")
	}
	result, err := f.module.Submit(t.Context(), plan, &providerfake.Executor{Submission: budgetRejected()}, newIntegrationPermitStore())
	if err != nil {
		t.Fatal(err)
	}
	if result.Persistent.Plan.Action != execution.PlanFinalize || result.Persistent.Plan.Job.Status != job.StatusFinalizing {
		t.Fatalf("disabled retries created a retryable Job state: %+v", result.Persistent.Plan)
	}
	assertRetryBudgetCount(t, f, 1)
}

func TestPostgresSubmitRetryStatusCodeMismatchStopsSafeHTTPRetry(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	policy := retrypolicy.Default()
	policy.StatusCodes = "429"
	policy.MaxRetries = 2
	setRetryPolicy(t, f, policy)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	if !plan.Job.RetryPolicyFrozen || plan.Job.RetryLimit == nil || *plan.Job.RetryLimit != 2 || plan.Job.RetryStatusCodes != "429" {
		t.Fatalf("Model retry policy was not frozen: %+v", plan.Job)
	}
	executor := &providerfake.Executor{Submission: budgetRejectedWithStatus(503, provider.RetryNewAttemptAny)}
	result, err := f.module.Submit(t.Context(), plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatal(err)
	}
	if result.Persistent.Plan.Action != execution.PlanFinalize || result.Persistent.Plan.Job.Status != job.StatusFinalizing || executor.SubmissionCount() != 1 {
		t.Fatalf("status outside the Model retry list was resubmitted: %+v", result.Persistent.Plan)
	}
	assertRetryBudgetCount(t, f, 1)
}

func TestPostgresSubmitRetryBudgetUnknownDoesNotResubmitOrConsume(t *testing.T) {
	for _, limit := range []int{0, 1} {
		t.Run(string(rune('0'+limit)), func(t *testing.T) {
			f := newExecutionIntegrationFixture(t)
			setRetryBudgetPolicy(t, f, limit)
			plan := prepareRetryBudgetPlan(t, f, f.now)
			// Simulate a process crash after durable authorization, without Submit.
			if _, err := f.repository.AuthorizeSubmit(t.Context(), budgetAuthorization(plan, f.now)); err != nil {
				t.Fatal(err)
			}
			plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
			if plan.Action != execution.PlanReconcile {
				t.Fatal("crashed authorization allowed another Submit")
			}
			executor := &providerfake.Executor{Reconciliation: provider.Reconciliation{Disposition: provider.ReconciliationUnknown, Failure: &provider.Failure{Class: provider.FailureTransport, Code: "unknown", Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}}
			permits := newIntegrationPermitStore()
			unknown, err := retryBudgetModule(t, f, f.now.Add(time.Minute)).Reconcile(t.Context(), plan, executor, permits)
			if err != nil {
				t.Fatal(err)
			}
			if unknown.Persistent.Plan.Action != execution.PlanReconcile || unknown.Persistent.ReleasePermits {
				t.Fatal("budget terminated an unknown operation")
			}
			assertRetryBudgetCount(t, f, 1)
			plan = prepareRetryBudgetPlan(t, f, f.now.Add(2*time.Minute))
			executor.Reconciliation = budgetNotAccepted()
			known, err := retryBudgetModule(t, f, f.now.Add(2*time.Minute)).Reconcile(t.Context(), plan, executor, permits)
			if err != nil {
				t.Fatal(err)
			}
			if limit == 0 {
				if known.Persistent.Plan.Action != execution.PlanFinalize {
					t.Fatal("exhausted proven-not-accepted did not finalize")
				}
			} else {
				if known.Persistent.Plan.Job.Status != job.StatusRetryWait {
					t.Fatal("remaining safe retry was lost")
				}
				plan = prepareRetryBudgetPlan(t, f, f.now.Add(3*time.Minute))
				executor.Submission = budgetNotSent()
				last, err := retryBudgetModule(t, f, f.now.Add(3*time.Minute)).Submit(t.Context(), plan, executor, permits)
				if err != nil {
					t.Fatal(err)
				}
				if last.Persistent.Plan.Action != execution.PlanFinalize {
					t.Fatal("last retry did not finalize")
				}
			}
			assertRetryBudgetCount(t, f, int64(limit+1))
			if executor.SubmissionCount() != limit {
				t.Fatal("reconciliation issued a Submit")
			}
		})
	}
}

func TestPostgresSubmitRetryBudgetDoesNotBlockAcceptedPolling(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	setRetryBudgetPolicy(t, f, 0)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: "accepted-budget-task"}}, PollResult: provider.PollResult{Disposition: provider.PollPending}}
	permits := newIntegrationPermitStore()
	if _, err := f.module.Submit(t.Context(), plan, executor, permits); err != nil {
		t.Fatal(err)
	}
	plan = prepareRetryBudgetPlan(t, f, f.now.Add(time.Minute))
	pending, err := retryBudgetModule(t, f, f.now.Add(time.Minute)).Poll(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if pending.Persistent.Plan.Action != execution.PlanPoll {
		t.Fatal("budget stopped polling")
	}
	plan = prepareRetryBudgetPlan(t, f, f.now.Add(2*time.Minute))
	executor.PollResult = provider.PollResult{Disposition: provider.PollFailed, Failure: &provider.Failure{Class: provider.FailureProvider, Code: "failed", Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: provider.ExchangeResponseCompleted}}
	failed, err := retryBudgetModule(t, f, f.now.Add(2*time.Minute)).Poll(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Persistent.Plan.Action != execution.PlanFinalize || executor.SubmissionCount() != 1 {
		t.Fatal("accepted failure regenerated")
	}
	assertRetryBudgetCount(t, f, 1)
}

func TestPostgresSubmitRetryBudgetAuthorizationIsAtomic(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	setRetryBudgetPolicy(t, f, 0)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	bad := budgetAuthorization(plan, f.now)
	if err := f.pool.QueryRow(t.Context(), `SELECT id FROM attempt_events WHERE attempt_id=$1 LIMIT 1`, plan.Attempt.ID).Scan(&bad.AttemptEventID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repository.AuthorizeSubmit(t.Context(), bad); err == nil {
		t.Fatal("duplicate event unexpectedly committed")
	}
	assertRetryBudgetCount(t, f, 0)
	var wait sync.WaitGroup
	errorsOut := make(chan error, 8)
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := f.repository.AuthorizeSubmit(context.Background(), budgetAuthorization(plan, f.now))
			errorsOut <- err
		}()
	}
	wait.Wait()
	close(errorsOut)
	success := 0
	for err := range errorsOut {
		if err == nil {
			success++
		} else if !errors.Is(err, execution.ErrStateConflict) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("authorizations=%d", success)
	}
	assertRetryBudgetCount(t, f, 1)
}

func TestPostgresSubmitRetryBudgetAuthorizationFenceSkipsProvider(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	setRetryBudgetPolicy(t, f, 0)
	plan := prepareRetryBudgetPlan(t, f, f.now)
	// The database is authoritative even when a stale caller has no usage.
	if _, err := f.pool.Exec(t.Context(), `UPDATE jobs SET submit_count=1 WHERE id=$1`, f.jobID); err != nil {
		t.Fatal(err)
	}
	executor := &providerfake.Executor{Submission: budgetNotSent()}
	permits := newIntegrationPermitStore()
	result, err := f.module.Submit(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if result.Persistent.Plan.Action != execution.PlanFinalize || executor.SubmissionCount() != 0 || !result.Persistent.ReleasePermits {
		t.Fatalf("exhausted fence=%+v calls=%d", result, executor.SubmissionCount())
	}
	assertRetryBudgetCount(t, f, 1)
}

func budgetNotSent() provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{Class: provider.FailureTransport, Code: "not_sent", Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
}
func budgetAmbiguous() provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: &provider.Failure{Class: provider.FailureTransport, Code: "unknown", Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}
}
func budgetRejected() provider.Submission {
	return budgetRejectedWithScope(provider.RetryNewAttemptAny)
}
func budgetRejectedWithScope(scope provider.RetryScope) provider.Submission {
	return budgetRejectedWithStatus(429, scope)
}
func budgetRejectedWithStatus(status int, scope provider.RetryScope) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionRejected, Failure: &provider.Failure{Class: provider.FailureRateLimited, Code: "rate_limited", Retry: scope, Liability: provider.LiabilityNone, Stage: provider.ExchangeResponseCompleted, UpstreamStatus: status}}
}
func budgetNotAccepted() provider.Reconciliation {
	return provider.Reconciliation{Disposition: provider.ReconciliationNotAccepted, Failure: &provider.Failure{Class: provider.FailureProvider, Code: "not_accepted", Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeResponseCompleted, UpstreamStatus: 429}}
}
func budgetAuthorization(plan execution.Plan, now time.Time) execution.SubmitAuthorization {
	return execution.SubmitAuthorization{Plan: plan, JobEventID: ulid.Make().String(), AttemptEventID: ulid.Make().String(), OutboxID: ulid.Make().String(), Now: now}
}

func setRetryBudgetPolicy(t *testing.T, f executionIntegrationFixture, limit int) {
	policy := retrypolicy.Default()
	policy.MaxRetries = limit
	setRetryPolicy(t, f, policy)
}

func setRetryPolicy(t *testing.T, f executionIntegrationFixture, policy retrypolicy.Policy) {
	t.Helper()
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE system_settings SET retry_enabled=$1, retry_status_codes=$2, retry_max_retries=$3 WHERE id=1`, policy.Enabled, policy.StatusCodes, policy.MaxRetries); err != nil {
		t.Fatal(err)
	}
}

func addRetryFallbackChannel(t *testing.T, f executionIntegrationFixture, modelRevisionID string) string {
	t.Helper()
	channel, credential := ulid.Make().String(), ulid.Make().String()
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO channels (id,tenant_id,name,protocol,max_remote_operations) VALUES ($1,$2,'Retry fallback','FAKE',13)`, []any{channel, f.tenantID}},
		{`INSERT INTO provider_credentials(id,tenant_id,channel_id,name) VALUES ($1,$2,$3,'Fallback key')`, []any{credential, f.tenantID, channel}},
		{`INSERT INTO model_revision_routes(tenant_id,model_revision_id,route_priority,channel_id,upstream_model_id,adapter_revision,template_revision) VALUES ($1,$2,1,$3,'fake-image-v1','fake/v1','')`, []any{f.tenantID, modelRevisionID, channel}},
	} {
		if _, err := f.pool.Exec(t.Context(), statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	return channel
}
func retryBudgetModule(t *testing.T, f executionIntegrationFixture, now time.Time) *execution.Module {
	t.Helper()
	repository, err := NewExecutionRepository(f.pool, ExecutionRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	clock := testkit.NewManualClock(now)
	module, err := execution.NewModule(repository, idgen.NewULIDGenerator(clock), clock, execution.DefaultModuleConfig())
	if err != nil {
		t.Fatal(err)
	}
	return module
}
func prepareRetryBudgetPlan(t *testing.T, f executionIntegrationFixture, now time.Time) execution.Plan {
	t.Helper()
	plan, err := retryBudgetModule(t, f, now).Prepare(t.Context(), latestExecutionWork(t, f))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
func assertRetryBudgetCount(t *testing.T, f executionIntegrationFixture, want int64) {
	t.Helper()
	var count int64
	if err := f.pool.QueryRow(t.Context(), `SELECT submit_count FROM jobs WHERE id=$1`, f.jobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("durable Submit count=%d, want %d", count, want)
	}
}
