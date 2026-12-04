package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func localImageHarness(t *testing.T, total int) artifactIntegrationHarness {
	t.Helper()
	fixture := newExecutionIntegrationFixture(t)
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE jobs SET expected_outputs=$3,
		canonical_request=jsonb_set(jsonb_set(canonical_request, '{output,Count}', to_jsonb($3::integer)),
		'{image_semantics}', '{"count":true}'::jsonb)
		WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID, total); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE channels SET processing_policy =
		'{"media":{"count_mode":"LOCAL","local_count_limit":10},"request":{},"errors":{}}'::jsonb WHERE tenant_id=$1`, fixture.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE system_settings SET retry_max_retries=0`); err != nil {
		t.Fatal(err)
	}
	return newArtifactIntegrationHarness(t, fixture, nil)
}

func singleLocalCompletion(t *testing.T) *provider.Completion {
	completion := integrationCompletion(t)
	_ = completion.Outputs[1].Inline.Close()
	completion.Outputs = completion.Outputs[:1]
	return completion
}

func TestPostgresLocalImagesResumeWithoutRepeatingCompletedUnits(t *testing.T) {
	harness := localImageHarness(t, 4)
	fixture := harness.fixture
	permits := newIntegrationPermitStore()
	seen := map[string]bool{}
	var final execution.Plan
	for index := 1; index <= 4; index++ {
		work := fixture.work
		if index > 1 {
			work = latestExecutionWork(t, fixture)
		}
		plan, err := harness.module.Prepare(t.Context(), work)
		if err != nil {
			t.Fatal(err)
		}
		replayed, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
		if err != nil || replayed.Attempt.ID != plan.Attempt.ID {
			t.Fatalf("prepare replay: %+v, %v", replayed, err)
		}
		policy := plan.Attempt.Route.ProcessingPolicy.Media
		if policy.LocalImageTotal != 4 || policy.LocalImageIndex != index || seen[plan.Attempt.ID] {
			t.Fatalf("unit %d: %+v", index, plan.Attempt)
		}
		seen[plan.Attempt.ID] = true
		effective, err := plan.EffectiveRequest()
		if err != nil || effective.Output.Count != 1 {
			t.Fatalf("single upstream count: %+v %v", effective, err)
		}
		executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
		submitted, err := harness.module.Submit(t.Context(), plan, executor, permits)
		if err != nil {
			t.Fatal(err)
		}
		if submitted.Completion == nil || executor.SubmissionCount() != 1 {
			t.Fatal("missing unit completion")
		}
		_, _, releases, held := permits.snapshot(plan.Attempt.ID)
		if releases != index || held {
			t.Fatal("completed unit retained remote capacity")
		}
		if index < 4 {
			if submitted.Completion.Plan.Job.Status != job.StatusRunning {
				t.Fatal("batch finalized before all units completed")
			}
		} else {
			final = submitted.Completion.Plan
			if len(submitted.Completion.Result.Artifacts) != 4 {
				t.Fatalf("aggregate contains %d images", len(submitted.Completion.Result.Artifacts))
			}
		}
		// Reconstruct the module/processor after each saved unit.
		harness.processor = harness.newProcessor(t, harness.repository)
		harness.module, err = execution.NewModule(fixture.repository, idgen.NewULIDGenerator(harness.clock), harness.clock,
			execution.DefaultModuleConfig(), execution.WithCompletionProcessor(harness.processor))
		if err != nil {
			t.Fatal(err)
		}
	}
	result, err := harness.module.Finalize(t.Context(), final)
	if err != nil || result.JobStatus != job.StatusSucceeded {
		t.Fatalf("finalize: %+v %v", result, err)
	}
	var count int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT jsonb_array_length(media2api_job_webhook_payload(j, 'JOB_SUCCEEDED', 'test')->'artifacts')
		FROM jobs j WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&count); err != nil || count != 4 {
		t.Fatalf("webhook artifact count %d: %v", count, err)
	}
	control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	artifacts, err := control.ListArtifacts(t.Context(), fixture.client, integrationClientProtocolIdentity(), mustPublicID(t, fixture.jobID, idPrefixJob))
	if err != nil || len(artifacts) != 4 {
		t.Fatalf("client artifacts=%d: %v", len(artifacts), err)
	}
}

func TestPostgresLocalImagesTransferRecoveryAndCancellation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "cancel"}[cancel], func(t *testing.T) {
			harness := localImageHarness(t, 3)
			fixture := harness.fixture
			failingStore := &failFirstPublishStore{StagingStore: harness.store, remaining: 1}
			processor := newIntegrationArtifactProcessor(t, harness.repository, failingStore, harness.clock)
			module, err := execution.NewModule(fixture.repository, idgen.NewULIDGenerator(harness.clock), harness.clock,
				execution.DefaultModuleConfig(), execution.WithCompletionProcessor(processor))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := module.Prepare(t.Context(), fixture.work)
			if err != nil {
				t.Fatal(err)
			}
			executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
			permits := newIntegrationPermitStore()
			if _, err := module.Submit(t.Context(), plan, executor, permits); err == nil {
				t.Fatal("expected interrupted transfer")
			}
			if cancel {
				control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
				request := newIntegrationCancelRequest(t, fixture.client, mustPublicID(t, fixture.jobID, idPrefixJob), harness.clock.Now())
				if err := control.Cancel(t.Context(), request); err != nil {
					t.Fatal(err)
				}
			}
			recovery := prepareCompletionRecovery(t, harness, fixture)
			if recovery.Action != execution.PlanTransfer || recovery.Attempt.ID != plan.Attempt.ID {
				t.Fatalf("transfer recovery: %+v", recovery)
			}
			recovered, err := harness.module.Transfer(t.Context(), recovery, permits)
			if err != nil || executor.SubmissionCount() != 1 || recovered.Plan.Attempt.Status != attempt.StatusSucceeded {
				t.Fatalf("recovered transfer: %+v %v", recovered, err)
			}
			if cancel {
				result, err := harness.module.Finalize(t.Context(), recovered.Plan)
				if err != nil || result.JobStatus != job.StatusCanceled {
					t.Fatalf("canceled result: %+v %v", result, err)
				}
				var attempts int
				if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM attempts WHERE tenant_id=$1 AND job_id=$2`, fixture.tenantID, fixture.jobID).Scan(&attempts); err != nil || attempts != 1 {
					t.Fatalf("canceled batch attempts=%d: %v", attempts, err)
				}
			} else {
				next, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
				if err != nil || next.Action != execution.PlanSubmit || next.Attempt.ID == plan.Attempt.ID || next.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex != 2 {
					t.Fatalf("next unit: %+v %v", next, err)
				}
			}
		})
	}
}

func TestPostgresLocalImagesUnknownOutcomeRetainsCurrentUnit(t *testing.T) {
	harness := localImageHarness(t, 3)
	fixture := harness.fixture
	plan, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionAmbiguous,
		Failure: &provider.Failure{Class: provider.FailureTransport, Code: "unknown_outcome", Message: "response lost",
			Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}}
	permits := newIntegrationPermitStore()
	submitted, err := harness.module.Submit(t.Context(), plan, executor, permits)
	if err != nil || submitted.Persistent.Plan.Action != execution.PlanReconcile {
		t.Fatalf("ambiguous unit: %+v %v", submitted, err)
	}
	harness.clock.Advance(time.Hour)
	recovery, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil || recovery.Attempt.ID != plan.Attempt.ID || recovery.Action != execution.PlanReconcile || recovery.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex != 1 {
		t.Fatalf("unknown outcome recovery: %+v %v", recovery, err)
	}
	executor.Reconciliation = provider.Reconciliation{Disposition: provider.ReconciliationCompleted, Completion: singleLocalCompletion(t)}
	if _, err := harness.module.Reconcile(t.Context(), recovery, executor, permits); err != nil {
		t.Fatal(err)
	}
	next, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil || next.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex != 2 || executor.SubmissionCount() != 1 {
		t.Fatalf("reconciled unit progress: %+v %v", next, err)
	}
}

func TestPostgresLocalImagesRetryKeepsUnitAndSharedBudget(t *testing.T) {
	harness := localImageHarness(t, 3)
	fixture := harness.fixture
	setRetryBudgetPolicy(t, fixture, 1)
	permits := newIntegrationPermitStore()
	first, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
	if _, err := harness.module.Submit(t.Context(), first, executor, permits); err != nil {
		t.Fatal(err)
	}
	second, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	executor.Submission = budgetRejectedWithScope(provider.RetryNewAttemptRoute)
	failed, err := harness.module.Submit(t.Context(), second, executor, permits)
	if err != nil || failed.Persistent.Plan.Job.Status != job.StatusRetryWait {
		t.Fatalf("safe retry: %+v %v", failed, err)
	}
	// Route changes must not reset the frozen unit or its completed siblings.
	if _, err := fixture.pool.Exec(t.Context(), `DELETE FROM model_revision_routes WHERE tenant_id=$1 AND model_revision_id=$2`, fixture.tenantID, second.Job.ModelRevisionID); err != nil {
		t.Fatal(err)
	}
	harness.clock.Advance(time.Hour)
	retry, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil || retry.Attempt.ID == second.Attempt.ID || retry.Attempt.Route.ChannelID != second.Attempt.Route.ChannelID || retry.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex != 2 {
		t.Fatalf("retry unit: %+v %v", retry, err)
	}
	executor.Submission = provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}
	if _, err := harness.module.Submit(t.Context(), retry, executor, permits); err != nil {
		t.Fatal(err)
	}
	third, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil || third.Attempt.Route.ProcessingPolicy.Media.LocalImageIndex != 3 {
		t.Fatalf("third unit: %+v %v", third, err)
	}
	executor.Submission = budgetRejectedWithScope(provider.RetryNewAttemptRoute)
	failed, err = harness.module.Submit(t.Context(), third, executor, permits)
	if err != nil || failed.Persistent.Plan.Action != execution.PlanFinalize || failed.Persistent.Plan.Job.SubmitCount != 4 {
		t.Fatalf("exhausted batch budget: %+v %v", failed, err)
	}
	terminal, err := harness.module.Finalize(t.Context(), failed.Persistent.Plan)
	if err != nil || terminal.JobStatus != job.StatusFailed {
		t.Fatalf("failed batch: %+v %v", terminal, err)
	}
	control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	artifacts, err := control.ListArtifacts(t.Context(), fixture.client, integrationClientProtocolIdentity(), mustPublicID(t, fixture.jobID, idPrefixJob))
	if err != nil || len(artifacts) != 2 {
		t.Fatalf("completed artifacts after failure=%d: %v", len(artifacts), err)
	}
}

func TestPostgresLocalImagesFinalCompletionWinsLateCancellation(t *testing.T) {
	harness := localImageHarness(t, 2)
	fixture := harness.fixture
	permits := newIntegrationPermitStore()
	first, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
	if _, err := harness.module.Submit(t.Context(), first, executor, permits); err != nil {
		t.Fatal(err)
	}
	last, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	executor.Submission = provider.Submission{Disposition: provider.SubmissionAmbiguous,
		Failure: &provider.Failure{Class: provider.FailureTransport, Code: "unknown_outcome", Message: "response lost",
			Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}
	if _, err := harness.module.Submit(t.Context(), last, executor, permits); err != nil {
		t.Fatal(err)
	}
	control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	cancel := newIntegrationCancelRequest(t, fixture.client, mustPublicID(t, fixture.jobID, idPrefixJob), harness.clock.Now())
	if err := control.Cancel(t.Context(), cancel); err != nil {
		t.Fatal(err)
	}
	harness.clock.Advance(time.Hour)
	recovery, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil || recovery.Action != execution.PlanReconcile || !recovery.Job.CancelRequested {
		t.Fatalf("late cancellation recovery: %+v %v", recovery, err)
	}
	executor.Reconciliation = provider.Reconciliation{Disposition: provider.ReconciliationCompleted, Completion: singleLocalCompletion(t)}
	reconciled, err := harness.module.Reconcile(t.Context(), recovery, executor, permits)
	if err != nil || reconciled.Completion == nil || len(reconciled.Completion.Result.Artifacts) != 2 {
		t.Fatalf("completed final unit: %+v %v", reconciled, err)
	}
	result, err := harness.module.Finalize(t.Context(), reconciled.Completion.Plan)
	if err != nil || result.JobStatus != job.StatusSucceeded || executor.SubmissionCount() != 2 {
		t.Fatalf("late cancellation result: %+v %v", result, err)
	}
}

func TestPostgresLocalImagesCancellationStopsRemainingUnits(t *testing.T) {
	harness := localImageHarness(t, 3)
	fixture := harness.fixture
	plan, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
	if _, err := harness.module.Submit(t.Context(), plan, executor, newIntegrationPermitStore()); err != nil {
		t.Fatal(err)
	}
	control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
	request := newIntegrationCancelRequest(t, fixture.client, mustPublicID(t, fixture.jobID, idPrefixJob), harness.clock.Now())
	if err := control.Cancel(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	var status string
	var attempts int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT status, (SELECT count(*) FROM attempts a WHERE a.tenant_id=j.tenant_id AND a.job_id=j.id)
		FROM jobs j WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != string(job.StatusCanceled) || attempts != 1 {
		t.Fatalf("canceled batch status=%s attempts=%d", status, attempts)
	}
}

func TestPostgresLocalImagesRetentionStartsAtBatchTermination(t *testing.T) {
	for _, mode := range []string{channelpolicy.SaveOnDemand, channelpolicy.SaveManaged} {
		for _, hours := range []int{0, 1} {
			for _, outcome := range []string{"success", "failure", "cancel"} {
				t.Run(fmt.Sprintf("%s/retention_%dh/%s", mode, hours, outcome), func(t *testing.T) {
					harness := localImageHarness(t, 2)
					fixture := harness.fixture
					var err error
					fixture.repository, err = NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
						MediaDefaults: func(context.Context) (channelpolicy.Media, error) {
							return channelpolicy.Media{OutputSaveMode: mode, OutputRetentionHours: &hours, ArtifactURLTTLSeconds: 60}, nil
						},
					})
					if err != nil {
						t.Fatal(err)
					}
					harness = newArtifactIntegrationHarness(t, fixture, nil)
					plan, err := harness.module.Prepare(t.Context(), fixture.work)
					if err != nil {
						t.Fatal(err)
					}
					permits := newIntegrationPermitStore()
					executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}}
					if _, err := harness.module.Submit(t.Context(), plan, executor, permits); err != nil {
						t.Fatal(err)
					}
					var firstExpiry *time.Time
					if err := fixture.pool.QueryRow(t.Context(), `SELECT expires_at FROM artifacts
						WHERE tenant_id=$1 AND job_id=$2 AND kind='OUTPUT' AND content_status='AVAILABLE'`, fixture.tenantID, fixture.jobID).Scan(&firstExpiry); err != nil {
						t.Fatal(err)
					}
					if hours == 0 {
						if firstExpiry != nil {
							t.Fatalf("permanent image unexpectedly expires at %v", firstExpiry)
						}
					} else if want := harness.clock.Now().Add(time.Duration(hours) * time.Hour); firstExpiry == nil || !firstExpiry.Equal(want) {
						t.Fatalf("first image expiry=%v, want retention expiry %s, independent of the 60s URL lifetime", firstExpiry, want)
					}

					// The first image's original lifetime elapses while the remaining
					// unit is still running. Termination must restore a full window.
					harness.clock.Advance(3*time.Hour + 15*time.Minute)
					if outcome == "cancel" {
						control := newIntegrationJobControlRepository(t, fixture.integrationFixture)
						request := newIntegrationCancelRequest(t, fixture.client, mustPublicID(t, fixture.jobID, idPrefixJob), harness.clock.Now())
						if err := control.Cancel(t.Context(), request); err != nil {
							t.Fatal(err)
						}
					} else {
						next, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
						if err != nil {
							t.Fatal(err)
						}
						executor.Submission = budgetRejectedWithScope(provider.RetryNewAttemptRoute)
						if outcome == "success" {
							executor.Submission = provider.Submission{Disposition: provider.SubmissionCompleted, Completion: singleLocalCompletion(t)}
						}
						submitted, err := harness.module.Submit(t.Context(), next, executor, permits)
						if err != nil {
							t.Fatal(err)
						}
						final := submitted.Persistent.Plan
						if submitted.Completion != nil {
							final = submitted.Completion.Plan
						}
						if _, err := harness.module.Finalize(t.Context(), final); err != nil {
							t.Fatal(err)
						}
					}
					var status string
					var terminalAt time.Time
					if err := fixture.pool.QueryRow(t.Context(), `SELECT status, terminal_at FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&status, &terminalAt); err != nil {
						t.Fatal(err)
					}
					wantStatus := map[string]job.Status{"success": job.StatusSucceeded, "failure": job.StatusFailed, "cancel": job.StatusCanceled}[outcome]
					if status != string(wantStatus) || !terminalAt.Equal(harness.clock.Now()) {
						t.Fatalf("batch ended as %s at %s, want %s at %s", status, terminalAt, wantStatus, harness.clock.Now())
					}
					var count, expiring int
					var earliest, latest *time.Time
					if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*), count(expires_at), min(expires_at), max(expires_at)
						FROM artifacts WHERE tenant_id=$1 AND job_id=$2 AND kind='OUTPUT' AND content_status='AVAILABLE'`, fixture.tenantID, fixture.jobID).Scan(&count, &expiring, &earliest, &latest); err != nil {
						t.Fatal(err)
					}
					wantCount := 1
					if outcome == "success" {
						wantCount = 2
					}
					if count != wantCount {
						t.Fatalf("saved outputs=%d, want %d", count, wantCount)
					}
					if hours == 0 {
						if expiring != 0 || earliest != nil || latest != nil {
							t.Fatalf("permanent outputs gained expiry after batch termination: expiring=%d earliest=%v latest=%v", expiring, earliest, latest)
						}
					} else if want := terminalAt.Add(time.Duration(hours) * time.Hour); expiring != count || earliest == nil || latest == nil || !earliest.Equal(want) || !latest.Equal(want) {
						t.Fatalf("batch output expiries: count=%d expiring=%d earliest=%v latest=%v, want all at %s", count, expiring, earliest, latest, want)
					}
				})
			}
		}
	}
}

func TestPostgresLocalImagesMultiImageUnitsRespectOverflowMode(t *testing.T) {
	multiCompletion := func(t *testing.T, count int) *provider.Completion {
		t.Helper()
		first := integrationCompletion(t)
		outputs := make([]provider.OutputSource, 0, count)
		for len(outputs) < count {
			batch := integrationCompletion(t)
			for _, out := range batch.Outputs {
				if len(outputs) < count {
					outputs = append(outputs, out)
				} else if out.Inline != nil {
					_ = out.Inline.Close()
				}
			}
		}
		for _, out := range first.Outputs {
			if out.Inline != nil {
				_ = out.Inline.Close()
			}
		}
		first.Outputs = outputs
		return first
	}

	for _, tc := range []struct {
		name      string
		total     int
		overflow  string
		batches   []int
		wantCount int
		wantCalls int
	}{
		{name: "n=4 truncate 3+2->4 in 2 calls", total: 4, overflow: "TRUNCATE", batches: []int{3, 2}, wantCount: 4, wantCalls: 2},
		{name: "n=4 keep_all 3+2->5 in 2 calls", total: 4, overflow: "KEEP_ALL", batches: []int{3, 2}, wantCount: 5, wantCalls: 2},
		{name: "n=1 truncate 3->1 in 1 call", total: 1, overflow: "TRUNCATE", batches: []int{3}, wantCount: 1, wantCalls: 1},
		{name: "n=1 keep_all 3->3 in 1 call", total: 1, overflow: "KEEP_ALL", batches: []int{3}, wantCount: 3, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newExecutionIntegrationFixture(t)
			if _, err := fixture.pool.Exec(t.Context(), `UPDATE jobs SET expected_outputs=$3,
				canonical_request=jsonb_set(jsonb_set(canonical_request, '{output,Count}', to_jsonb($3::integer)),
				'{image_semantics}', '{"count":true}'::jsonb)
				WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID, tc.total); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.pool.Exec(t.Context(), `UPDATE system_settings SET image_count_mode='LOCAL', local_count_limit=10, local_count_overflow_mode=$1, retry_max_retries=0`, tc.overflow); err != nil {
				t.Fatal(err)
			}
			settingsRepo, err := NewSystemSettingsRepository(fixture.pool, nil, "LOCAL")
			if err != nil {
				t.Fatal(err)
			}
			fixture.repository, err = NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
				MediaDefaults: func(ctx context.Context) (channelpolicy.Media, error) {
					s, getErr := settingsRepo.GetSystemSettings(ctx)
					if getErr != nil {
						return channelpolicy.Media{}, getErr
					}
					return channelpolicy.Media{
						Storage: "LOCAL", UploadTimeoutSeconds: 30, OutputSaveMode: "ON_DEMAND", ArtifactURLTTLSeconds: 900,
						CountMode: s.ImageCountMode, LocalCountLimit: s.LocalCountLimit, LocalCountOverflowMode: s.LocalCountOverflowMode,
						DefaultCount: s.DefaultImageCount, MaxCount: s.MaxImageCount,
						OutputFormatMode: s.OutputFormatMode, ResponseFormatMode: s.ResponseFormatMode,
					}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			harness := newArtifactIntegrationHarness(t, fixture, nil)
			permits := newIntegrationPermitStore()
			var final execution.Plan
			for callIdx, batchSize := range tc.batches {
				work := fixture.work
				if callIdx > 0 {
					work = latestExecutionWork(t, fixture)
				}
				plan, err := harness.module.Prepare(t.Context(), work)
				if err != nil {
					t.Fatalf("Prepare(%d): %v", callIdx, err)
				}
				executor := &providerfake.Executor{Submission: provider.Submission{
					Disposition: provider.SubmissionCompleted,
					Completion:  multiCompletion(t, batchSize),
				}}
				submitted, err := harness.module.Submit(t.Context(), plan, executor, permits)
				if err != nil {
					t.Fatalf("Submit(%d): %v", callIdx, err)
				}
				if callIdx+1 < tc.wantCalls {
					if submitted.Completion.Plan.Job.Status != job.StatusRunning {
						t.Fatalf("call %d ended as %s, want RUNNING", callIdx+1, submitted.Completion.Plan.Job.Status)
					}
				} else {
					if submitted.Completion.Plan.Job.Status != job.StatusFinalizing {
						t.Fatalf("final call ended as %s, want FINALIZING", submitted.Completion.Plan.Job.Status)
					}
					if len(submitted.Completion.Result.Artifacts) != tc.wantCount {
						t.Fatalf("delivered artifacts = %d, want %d", len(submitted.Completion.Result.Artifacts), tc.wantCount)
					}
					final = submitted.Completion.Plan
				}
			}
			finalized, err := harness.module.Finalize(t.Context(), final)
			if err != nil || finalized.JobStatus != job.StatusSucceeded {
				t.Fatalf("Finalize() = %+v, %v", finalized, err)
			}
		})
	}
}
