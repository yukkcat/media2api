package postgres

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresImageCountFailureIsDurableWithoutResubmission(t *testing.T) {
	for _, phase := range []string{"submit", "poll", "reconcile"} {
		t.Run(phase, func(t *testing.T) {
			fixture := newExecutionIntegrationFixture(t)
			plan, err := fixture.module.Prepare(t.Context(), fixture.work)
			if err != nil {
				t.Fatal(err)
			}
			completion := &provider.Completion{
				Outputs: []provider.OutputSource{{
					Kind: provider.OutputSourceInline, MediaType: "image/png",
					Inline: io.NopCloser(strings.NewReader("count rejection must precede image transfer")),
				}},
				NativeResponse: &media.ProtocolPayload{
					Protocol: "GEMINI",
					Body:     json.RawMessage(`{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":""}}]}}]}`),
					Images:   []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}},
				},
			}
			executor := &providerfake.Executor{
				Submission:     provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion},
				Reconciliation: provider.NewReviewRequired("lookup_unavailable", "provider has no lookup"),
			}
			switch phase {
			case "poll":
				executor.Submission = provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: "count-test"}}
				executor.PollResult = provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
			case "reconcile":
				executor.Submission = provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: &provider.Failure{
					Class: provider.FailureTransport, Code: "response_interrupted", Retry: provider.RetryReconcile,
					Liability: provider.LiabilityPossible, Stage: provider.ExchangeResponseStarted,
				}}
				executor.Reconciliation = provider.Reconciliation{Disposition: provider.ReconciliationCompleted, Completion: completion}
			}
			permits := newIntegrationPermitStore()
			submitted, err := fixture.module.Submit(t.Context(), plan, executor, permits)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "poll" {
				_, err = fixture.module.Poll(t.Context(), submitted.Persistent.Plan, executor, permits)
			} else {
				_, err = fixture.module.Reconcile(t.Context(), submitted.Persistent.Plan, executor, permits)
			}
			if err != nil {
				t.Fatal(err)
			}
			terminal, err := fixture.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
			if err != nil {
				t.Fatal(err)
			}
			failure := terminal.Attempt.Failure
			if terminal.Action != execution.PlanFinalize || terminal.Attempt.Status != attempt.StatusFailed ||
				failure == nil || failure.Code != "invalid_output_count" || failure.PublicStatus != 502 ||
				!strings.Contains(failure.PublicMessage, "native response protocol does not match") || failure.Retry != provider.RetryNone {
				t.Fatalf("count failure was not persisted for finalization: %+v", terminal)
			}
			finalized, err := fixture.module.Finalize(t.Context(), terminal)
			if err != nil || finalized.JobStatus != job.StatusFailed {
				t.Fatalf("Finalize() = %+v, %v", finalized, err)
			}
			_, _, releases, held := permits.snapshot(plan.Attempt.ID)
			if held || releases != 1 || executor.SubmissionCount() != 1 {
				t.Fatalf("count failure replayed generation or retained capacity: held=%t releases=%d submissions=%d", held, releases, executor.SubmissionCount())
			}
		})
	}
}

func TestPostgresNativeCountModeAcceptsExtraUpstreamImages(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	plan, err := fixture.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.ValidateOutputCount(plan.Job.ExpectedOutputs+2, nil, nil); err != nil {
		t.Fatalf("ValidateOutputCount() rejected extra upstream images in NATIVE mode: %v", err)
	}
}
