package postgres

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresUnrecoverableResponsePreservesFailureAndFinalizesImmediately(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	original := provider.Failure{
		Class: provider.FailureProvider, Code: "invalid_native_response", Param: "response",
		Message: "Gemini response has no completion evidence", Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: provider.ExchangeResponseCompleted,
		ExchangeID: "original-request", UpstreamStatus: 200,
		PublicStatus: 502, PublicMessage: "The upstream returned an invalid image response",
	}
	executor := &providerfake.Executor{
		Submission:     provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: &original},
		Reconciliation: provider.NewReviewRequired("lookup_unavailable", "supplier offers no lookup"),
	}
	permits := newIntegrationPermitStore()
	submitted, err := fixture.module.Submit(t.Context(), plan, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	if submitted.Persistent.Plan.Action != execution.PlanReconcile || !submitted.Persistent.NextActionAt.Equal(fixture.now) {
		t.Fatalf("completed response was delayed: %+v", submitted.Persistent)
	}
	if !reflect.DeepEqual(submitted.Persistent.Plan.Attempt.Failure, submitted.Submission.Failure) ||
		submitted.Persistent.Plan.Attempt.Failure == submitted.Submission.Failure {
		t.Fatal("submission plan lost failure evidence or retained caller-owned failure")
	}
	reloaded, err := fixture.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.Attempt.Failure, submitted.Submission.Failure) || reloaded.Attempt.FailureRetry != provider.RetryReconcile {
		t.Fatalf("persisted failure was not restored: %+v", reloaded.Attempt)
	}
	cloned := cloneExecutionPlan(reloaded)
	cloned.Attempt.Failure.Message = "changed copy"
	if reloaded.Attempt.Failure.Message != original.Message {
		t.Fatal("plan clone shares failure evidence")
	}
	reconciled, err := fixture.module.Reconcile(t.Context(), reloaded, executor, permits)
	if err != nil {
		t.Fatal(err)
	}
	want := *submitted.Submission.Failure
	want.Retry, want.RetryAfter, want.RetrySuppressed = provider.RetryNone, 0, true
	if reconciled.Persistent.Plan.Action != execution.PlanFinalize ||
		reconciled.Persistent.Plan.Attempt.Status != attempt.StatusFailed ||
		!reconciled.Persistent.NextActionAt.Equal(fixture.now) || !reconciled.Persistent.ReleasePermits ||
		!reflect.DeepEqual(reconciled.Persistent.Plan.Attempt.Failure, &want) {
		t.Fatalf("unrecoverable response did not finalize with its original evidence: %+v", reconciled)
	}
	if !reflect.DeepEqual(reloaded.Attempt.Failure, submitted.Submission.Failure) {
		t.Fatal("reconciliation mutated its input evidence")
	}
	_, _, releases, held := permits.snapshot(plan.Attempt.ID)
	if releases != 1 || held || executor.SubmissionCount() != 1 {
		t.Fatalf("failure replayed or kept capacity: releases=%d held=%t submissions=%d", releases, held, executor.SubmissionCount())
	}
	finalizePlan, err := fixture.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(finalizePlan.Attempt.Failure, &want) {
		t.Fatalf("terminal evidence changed after reload: %+v", finalizePlan.Attempt.Failure)
	}
	finalized, err := fixture.module.Finalize(t.Context(), finalizePlan)
	if err != nil {
		t.Fatal(err)
	}
	if finalized.JobStatus != job.StatusFailed {
		t.Fatalf("terminal job = %s, want FAILED", finalized.JobStatus)
	}
	var stored []byte
	var submissions, attempts int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT a.failure, j.submit_count,
		(SELECT COUNT(*) FROM attempts WHERE job_id = j.id)
		FROM attempts a JOIN jobs j ON j.id = a.job_id WHERE a.id = $1`, plan.Attempt.ID).
		Scan(&stored, &submissions, &attempts); err != nil {
		t.Fatal(err)
	}
	var document failureDocument
	if err := json.Unmarshal(stored, &document); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(document.providerFailure(), &want) || submissions != 1 || attempts != 1 {
		t.Fatalf("terminal failure or no-replay guarantee lost: failure=%+v submissions=%d attempts=%d", document, submissions, attempts)
	}
}
