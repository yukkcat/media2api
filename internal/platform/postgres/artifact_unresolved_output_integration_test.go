package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"io"
	"strings"
	"testing"
	"time"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/domain/attempt"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

// This covers the database contract that provider unit tests cannot exercise:
// an opaque URL is reserved before acquisition and its verified MIME replaces
// both the manifest and reservation in the evidence transaction.
func TestPostgresUnresolvedRemoteOutputLifecycle(t *testing.T) {
	for _, failure := range []string{"none", "record", "publish"} {
		t.Run(failure, func(t *testing.T) {
			fixture := newExecutionIntegrationFixture(t)
			harness := newArtifactIntegrationHarness(t, fixture, nil)
			repository := &unresolvedOutputRepository{Repository: harness.repository, failSecondRecord: failure == "record"}
			store := harness.store
			if failure == "publish" {
				store = &failFirstPublishStore{StagingStore: store, remaining: 1}
			}
			content := [][]byte{
				integrationPNG(t, 3, 2, color.RGBA{R: 255, A: 255}),
				integrationPNG(t, 2, 4, color.RGBA{B: 255, A: 255}),
			}
			links := []string{
				"https://cdn.example.test/render-one?signature=private-one",
				"https://cdn.example.test/render-two?signature=private-two",
			}
			reader := &unresolvedOutputReader{open: func(ctx context.Context, link string) (artifactfetch.Result, error) {
				position := -1
				for index, expected := range links {
					if link == expected {
						position = index
					}
				}
				if position < 0 {
					return artifactfetch.Result{}, errors.New("unexpected remote output")
				}
				assertUnresolvedOutputReserved(t, fixture, position)
				body := &unresolvedOutputBody{Reader: bytes.NewReader(content[position]), beforeRead: func() {
					assertUnresolvedOutputReserved(t, fixture, position)
				}}
				// Neither the Provider nor the HTTP source supplies image MIME
				// or a length. Only the verified bytes may resolve the reservation.
				return artifactfetch.Result{Body: body, ContentLength: -1}, nil
			}}
			processor := newUnresolvedOutputProcessor(t, harness, repository, store, reader)
			module, err := execution.NewModule(fixture.repository, idgen.NewULIDGenerator(harness.clock), harness.clock,
				execution.DefaultModuleConfig(), execution.WithCompletionProcessor(processor))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := module.Prepare(t.Context(), fixture.work)
			if err != nil {
				t.Fatal(err)
			}
			executor := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted,
				Completion: &provider.Completion{Outputs: []provider.OutputSource{
					{Kind: provider.OutputSourceRemoteURL, MediaType: artifactapp.UnresolvedImageMediaType, URL: links[0]},
					{Kind: provider.OutputSourceRemoteURL, MediaType: artifactapp.UnresolvedImageMediaType, URL: links[1]},
				}},
			}}
			permits := newIntegrationPermitStore()
			submitted, submitErr := module.Submit(t.Context(), plan, executor, permits)
			var completed execution.CompletionProcessingResult
			if failure == "none" {
				if submitErr != nil || submitted.Completion == nil {
					t.Fatalf("Submit() = %+v, %v", submitted, submitErr)
				}
				completed = *submitted.Completion
			} else {
				if submitErr == nil {
					t.Fatal("injected persistence failure did not interrupt completion")
				}
				if reader.calls != 2 || executor.SubmissionCount() != 1 {
					t.Fatalf("provider submissions=%d remote downloads=%d before recovery", executor.SubmissionCount(), reader.calls)
				}
				if failure == "record" {
					assertUnresolvedOutputReserved(t, fixture, 1)
				}
				// The replacement module has no remote Reader. Recovery must use
				// the two staging objects and the same provider Attempt only.
				assertHandoffRecoveryBoundary(t, fixture, repository.begin.RecoveryNotBefore)
				waitingPlan, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
				if err != nil || waitingPlan.Action != execution.PlanWait || waitingPlan.Attempt == nil ||
					!waitingPlan.Attempt.NextActionAt.Equal(postgresTimestamp(repository.begin.RecoveryNotBefore)) {
					t.Fatalf("Prepare() before recovery boundary = %+v, %v", waitingPlan, err)
				}
				if wait := repository.begin.RecoveryNotBefore.Sub(harness.clock.Now()); wait > 0 {
					harness.clock.Advance(wait)
				}
				recoveryPlan, err := harness.module.Prepare(t.Context(), latestExecutionWork(t, fixture))
				if err != nil || recoveryPlan.Action != execution.PlanTransfer {
					t.Fatalf("Prepare() at recovery boundary = %+v, %v", recoveryPlan, err)
				}
				completed, err = harness.module.Transfer(t.Context(), recoveryPlan, permits)
				if err != nil {
					t.Fatal(err)
				}
			}
			if completed.Plan.Action != execution.PlanFinalize || completed.Plan.Attempt.Status != attempt.StatusSucceeded || reader.calls != 2 || executor.SubmissionCount() != 1 {
				t.Fatalf("completion=%+v downloads=%d submissions=%d", completed, reader.calls, executor.SubmissionCount())
			}
			for _, output := range completed.Result.Artifacts {
				if output.External || output.MediaType != "image/png" || output.SizeBytes < 1 || output.Width < 1 || output.Height < 1 {
					t.Fatalf("unverified final output: %+v", output)
				}
			}
			assertResolvedOutputHandoff(t, fixture, plan.Attempt.ID)

			// Replay the original completion after its MIME has become known.
			replayed, err := harness.repository.BeginCompletionHandoff(t.Context(), repository.begin)
			if err != nil || replayed.Status != artifactapp.CompletionHandoffCommitted || replayed.Artifacts[0].ID != completed.Result.Artifacts[0].ArtifactID {
				t.Fatalf("unresolved source replay = %+v, %v", replayed, err)
			}
			conflicting := repository.begin
			conflicting.Manifest = conflicting.Manifest.Clone()
			conflicting.Manifest.OutputMediaTypes[0] = "image/jpeg"
			conflicting.Reservations = append([]artifactapp.Reservation(nil), conflicting.Reservations...)
			conflicting.Reservations[0].MediaType = "image/jpeg"
			if _, err := harness.repository.BeginCompletionHandoff(t.Context(), conflicting); !errors.Is(err, artifactapp.ErrCompletionAlreadyBegun) {
				t.Fatalf("known MIME mismatch error = %v", err)
			}
			finalized, err := harness.module.Finalize(t.Context(), completed.Plan)
			if err != nil || finalized.JobStatus != job.StatusSucceeded {
				t.Fatalf("Finalize() = %+v, %v", finalized, err)
			}
			assertFinalizationFacts(t, fixture, job.StatusSucceeded)
			_, _, releases, held := permits.snapshot(plan.Attempt.ID)
			if releases != 1 || held {
				t.Fatalf("completion permit releases=%d held=%t", releases, held)
			}
		})
	}
}

func assertHandoffRecoveryBoundary(t *testing.T, fixture executionIntegrationFixture, expected time.Time) {
	t.Helper()
	var jobBoundary, attemptBoundary, outboxBoundary time.Time
	if err := fixture.pool.QueryRow(t.Context(),
		"SELECT job.next_action_at, attempt.next_action_at, outbox.available_at "+
			"FROM jobs job JOIN artifact_completion_handoffs handoff ON handoff.tenant_id=job.tenant_id AND handoff.job_id=job.id "+
			"JOIN attempts attempt ON attempt.tenant_id=handoff.tenant_id AND attempt.job_id=handoff.job_id AND attempt.id=handoff.attempt_id "+
			"JOIN outbox_events outbox ON outbox.tenant_id=job.tenant_id AND outbox.aggregate_id=job.id "+
			"AND outbox.aggregate_version=job.version AND outbox.action='EXECUTE' "+
			"WHERE job.tenant_id=$1 AND job.id=$2",
		fixture.tenantID, fixture.jobID,
	).Scan(&jobBoundary, &attemptBoundary, &outboxBoundary); err != nil {
		t.Fatal(err)
	}
	want := postgresTimestamp(expected)
	if !jobBoundary.Equal(want) || !attemptBoundary.Equal(want) || !outboxBoundary.Equal(want) {
		t.Fatalf("handoff recovery boundary job=%s attempt=%s outbox=%s, want %s", jobBoundary, attemptBoundary, outboxBoundary, expected)
	}
}

func postgresTimestamp(value time.Time) time.Time {
	return value.UTC().Truncate(time.Microsecond)
}

type unresolvedOutputRepository struct {
	artifactapp.Repository
	begin            artifactapp.BeginHandoffRequest
	failSecondRecord bool
}

func (repository *unresolvedOutputRepository) BeginCompletionHandoff(ctx context.Context, request artifactapp.BeginHandoffRequest) (artifactapp.CompletionHandoff, error) {
	repository.begin = request
	return repository.Repository.BeginCompletionHandoff(ctx, request)
}

func (repository *unresolvedOutputRepository) RecordCompletionHandoffOutput(ctx context.Context, request artifactapp.RecordCompletionHandoffOutputRequest) (artifactapp.CompletionHandoff, error) {
	if repository.failSecondRecord && request.Position == 1 {
		repository.failSecondRecord = false
		return artifactapp.CompletionHandoff{}, errors.New("injected evidence transaction failure")
	}
	return repository.Repository.RecordCompletionHandoffOutput(ctx, request)
}

type unresolvedOutputReader struct {
	open  func(context.Context, string) (artifactfetch.Result, error)
	calls int
}

func (reader *unresolvedOutputReader) Open(ctx context.Context, link string) (artifactfetch.Result, error) {
	reader.calls++
	return reader.open(ctx, link)
}

type unresolvedOutputBody struct {
	io.Reader
	beforeRead func()
}

func (body *unresolvedOutputBody) Read(buffer []byte) (int, error) {
	body.beforeRead()
	return body.Reader.Read(buffer)
}

func (body *unresolvedOutputBody) Close() error { return nil }

func newUnresolvedOutputProcessor(t *testing.T, harness artifactIntegrationHarness, repository artifactapp.Repository, store artifactapp.StagingStore, reader artifactfetch.Reader) *artifactapp.Processor {
	t.Helper()
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{MaxPixels: 16_000_000, MaxDimension: 8192})
	if err != nil {
		t.Fatal(err)
	}
	processor, err := artifactapp.NewProcessor(repository, store, reader, validator, idgen.NewULIDGenerator(harness.clock), harness.clock,
		artifactapp.ProcessorConfig{StoreName: "local", MaxObjectBytes: 4 << 20, PersistenceTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return processor
}

func assertUnresolvedOutputReserved(t *testing.T, fixture executionIntegrationFixture, position int) {
	t.Helper()
	var handoffStatus, jobStatus, attemptStatus, artifactStatus, artifactMIME, manifestMIME string
	var evidenceMissing bool
	if err := fixture.pool.QueryRow(t.Context(),
		"SELECT h.status, j.status, a.status, artifact.content_status, artifact.media_type, "+
			"h.document->'manifest'->'output_media_types'->>$3, (h.document->'outputs'->$3->'evidence') IS NULL "+
			"FROM artifact_completion_handoffs h "+
			"JOIN jobs j ON j.tenant_id=h.tenant_id AND j.id=h.job_id "+
			"JOIN attempts a ON a.tenant_id=h.tenant_id AND a.id=h.attempt_id "+
			"JOIN attempt_output_artifacts link ON link.tenant_id=h.tenant_id AND link.attempt_id=h.attempt_id AND link.position=$3 "+
			"JOIN artifacts artifact ON artifact.tenant_id=link.tenant_id AND artifact.id=link.artifact_id "+
			"WHERE h.tenant_id=$1 AND h.job_id=$2", fixture.tenantID, fixture.jobID, position,
	).Scan(&handoffStatus, &jobStatus, &attemptStatus, &artifactStatus, &artifactMIME, &manifestMIME, &evidenceMissing); err != nil {
		t.Fatal(err)
	}
	if handoffStatus != "STAGING" || jobStatus != "STORING_ARTIFACTS" || attemptStatus != "COMPLETION_PENDING" || artifactStatus != "RESERVED" || artifactMIME != artifactapp.UnresolvedImageMediaType || manifestMIME != artifactapp.UnresolvedImageMediaType || !evidenceMissing {
		t.Fatalf("remote read before unresolved handoff: %s/%s/%s artifact=%s/%s manifest=%s missing=%t", handoffStatus, jobStatus, attemptStatus, artifactStatus, artifactMIME, manifestMIME, evidenceMissing)
	}
}

func assertResolvedOutputHandoff(t *testing.T, fixture executionIntegrationFixture, attemptID string) {
	t.Helper()
	var document []byte
	var status string
	var artifacts int
	if err := fixture.pool.QueryRow(t.Context(),
		"SELECT h.status,h.document,(SELECT count(*) FROM artifacts WHERE tenant_id=h.tenant_id AND job_id=h.job_id AND kind='OUTPUT' AND content_status='AVAILABLE' AND media_type='image/png') "+
			"FROM artifact_completion_handoffs h WHERE h.tenant_id=$1 AND h.attempt_id=$2", fixture.tenantID, attemptID).Scan(&status, &document, &artifacts); err != nil {
		t.Fatal(err)
	}
	var decoded artifactCompletionHandoffDocument
	if err := json.Unmarshal(document, &decoded); err != nil {
		t.Fatal(err)
	}
	if status != "COMMITTED" || artifacts != 2 || len(decoded.Outputs) != 2 || len(decoded.Manifest.OutputMediaTypes) != 2 || strings.Contains(string(document), "private-") || strings.Contains(string(document), artifactapp.UnresolvedImageMediaType) {
		t.Fatalf("handoff status=%s artifacts=%d document=%s", status, artifacts, document)
	}
	for position, output := range decoded.Outputs {
		if output.Evidence == nil || output.Evidence.Metadata.MediaType != "image/png" || decoded.Manifest.OutputMediaTypes[position] != "image/png" {
			t.Fatalf("output %d did not atomically resolve its manifest and evidence MIME", position)
		}
	}
}
