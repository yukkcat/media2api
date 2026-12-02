package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestPostgresInputPreparationQueuesOnlyAfterFinalInput(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newInputPreparationIntegrationRepository(t, fixture)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		inputPreparationIntegrationCommand("idem-input-prep-final-0001", 2),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	now := inputPreparationDatabaseNow(t, fixture)

	first := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-first", now)
	first = makeInputPreparationAvailable(t, repository, first, now.Add(time.Millisecond))
	firstState, err := repository.Complete(context.Background(), inputprep.CompletionRequest{
		Preparation: first,
		EventID:     ulid.Make().String(),
		OutboxID:    ulid.Make().String(),
		Now:         now.Add(4 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("Complete(first) error = %v", err)
	}
	if !firstState.MorePending || firstState.JobQueued || firstState.JobVersion != 1 {
		t.Fatalf("first completion state = %+v", firstState)
	}
	assertInputPreparationJobState(t, fixture, jobID, job.StatusPreparingInputs, 1, 0)

	second := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-second", now.Add(10*time.Millisecond))
	if second.ArtifactID == first.ArtifactID {
		t.Fatal("second claim returned the completed Input preparation")
	}
	second = makeInputPreparationAvailable(t, repository, second, now.Add(11*time.Millisecond))

	const contenders = 8
	start := make(chan struct{})
	results := make(chan inputprep.CompletionState, contenders)
	errorsChannel := make(chan error, contenders)
	var wait sync.WaitGroup
	wait.Add(contenders)
	for range contenders {
		go func() {
			defer wait.Done()
			<-start
			state, completeErr := repository.Complete(context.Background(), inputprep.CompletionRequest{
				Preparation: second,
				EventID:     ulid.Make().String(),
				OutboxID:    ulid.Make().String(),
				Now:         now.Add(20 * time.Millisecond),
			})
			if completeErr != nil {
				errorsChannel <- completeErr
				return
			}
			results <- state
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errorsChannel)

	succeeded := 0
	for state := range results {
		succeeded++
		if !state.JobQueued || state.MorePending || state.JobVersion != 2 {
			t.Errorf("final completion state = %+v", state)
		}
	}
	conflicts := 0
	for completeErr := range errorsChannel {
		if !errors.Is(completeErr, inputprep.ErrStateConflict) {
			t.Errorf("concurrent Complete() error = %v", completeErr)
			continue
		}
		conflicts++
	}
	if succeeded != 1 || conflicts != contenders-1 {
		t.Fatalf("concurrent completions succeeded=%d conflicts=%d, want 1/%d", succeeded, conflicts, contenders-1)
	}
	assertInputPreparationJobState(t, fixture, jobID, job.StatusQueued, 2, 1)
}

func TestPostgresInputPreparationRetryCanBeReclaimed(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newInputPreparationIntegrationRepository(t, fixture)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		inputPreparationIntegrationCommand("idem-input-prep-reclaim-0001", 1),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	now := inputPreparationDatabaseNow(t, fixture)
	preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-first-attempt", now)

	nextAttemptAt := now.Add(time.Second)
	if err := repository.MarkRetry(context.Background(), inputprep.RetryRequest{
		Preparation:   preparation,
		EventID:       ulid.Make().String(),
		Code:          "input_download_failed",
		Message:       "remote image download failed",
		NextAttemptAt: nextAttemptAt,
		Now:           now.Add(time.Millisecond),
	}); err != nil {
		t.Fatalf("MarkRetry() error = %v", err)
	}

	reclaimed, found, err := repository.ClaimForJob(context.Background(), inputprep.ClaimRequest{
		TenantID:       fixture.tenantID,
		JobID:          jobID,
		LeaseOwner:     "worker-second-attempt",
		LeaseExpiresAt: nextAttemptAt.Add(time.Minute),
		Now:            nextAttemptAt,
	})
	if err != nil {
		t.Fatalf("ClaimForJob() after retry error = %v", err)
	}
	if !found {
		t.Fatal("ClaimForJob() after retry found no preparation")
	}
	if reclaimed.Status != inputprep.StatusFetching {
		t.Fatalf("reclaimed status = %s, want %s", reclaimed.Status, inputprep.StatusFetching)
	}
	if reclaimed.LastErrorCode != "" || reclaimed.LastErrorMessage != "" {
		t.Fatalf("reclaimed error fields = %q / %q, want empty", reclaimed.LastErrorCode, reclaimed.LastErrorMessage)
	}
}

func TestPostgresIntakeSeparatesPreparedInputDestinationFromStaging(t *testing.T) {
	fixture := newIntegrationFixture(t)
	command := inputPreparationIntegrationCommand("idem-input-prep-paths-0001", 1)
	created, err := fixture.module.CreateJob(context.Background(), fixture.client, command)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)

	var artifactID, objectKey string
	err = fixture.pool.QueryRow(context.Background(), `
SELECT artifact.id, artifact.object_key
FROM artifacts AS artifact
JOIN input_artifact_preparations AS preparation
  ON preparation.tenant_id = artifact.tenant_id
 AND preparation.job_id = artifact.job_id
 AND preparation.artifact_id = artifact.id
WHERE artifact.tenant_id = $1 AND artifact.job_id = $2
`, fixture.tenantID, jobID).Scan(&artifactID, &objectKey)
	if err != nil {
		t.Fatalf("load prepared input artifact: %v", err)
	}

	wantObjectKey := fmt.Sprintf("tenants/%s/input-artifacts/%s", fixture.tenantID, artifactID)
	if objectKey != wantObjectKey {
		t.Fatalf("prepared input object key = %q, want %q", objectKey, wantObjectKey)
	}
	stagingKey := fmt.Sprintf("tenants/%s/input-preparation-staging/%s/%s", fixture.tenantID, jobID, artifactID)
	if objectKey == stagingKey {
		t.Fatalf("prepared input destination %q matches its staging key", objectKey)
	}
}

func TestPostgresInputPreparationRebindsUnifiedAsyncImageContractWithoutDeclaredMime(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newInputPreparationIntegrationRepository(t, fixture)
	command := inputPreparationIntegrationCommand("idem-input-prep-unified-contract-0001", 1)
	command.ClientProtocol = intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
	command.CanonicalRequest.Output.Count = 1
	command.InputPreparations[0].DeclaredMediaType = ""
	command.CanonicalRequest.Inputs[0].MediaType = ""
	created, err := fixture.module.CreateJob(context.Background(), fixture.client, command)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	if created.Job.CanonicalRequest.ImageContract != nil {
		t.Fatal("image contract was bound before the URL media type was verified")
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	now := inputPreparationDatabaseNow(t, fixture)
	preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-unified-contract", now)
	preparation = makeInputPreparationAvailable(t, repository, preparation, now)
	state, err := repository.Complete(context.Background(), inputprep.CompletionRequest{
		Preparation: preparation,
		EventID:     ulid.Make().String(),
		OutboxID:    ulid.Make().String(),
		Now:         now.Add(4 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if !state.JobQueued {
		t.Fatalf("completion state = %+v", state)
	}
	var payload []byte
	if err := fixture.pool.QueryRow(context.Background(), `SELECT canonical_request FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, jobID).Scan(&payload); err != nil {
		t.Fatalf("read prepared Canonical Request: %v", err)
	}
	request, err := decodeCanonicalRequest(payload, mustDatabaseID(t, created.Job.CanonicalRequest.RequestID, idPrefixRequest))
	if err != nil {
		t.Fatalf("decode prepared Canonical Request: %v", err)
	}
	if request.ImageContract == nil || len(request.ImageContract.Assets) != 1 || request.ImageContract.Assets[0].MediaType != "image/png" {
		t.Fatalf("prepared image contract = %+v", request.ImageContract)
	}
	wantID := "art_" + preparation.ArtifactID
	if len(request.Inputs) != 1 || request.Inputs[0].ArtifactID != wantID || request.ImageContract.Assets[0].Source.ArtifactID != wantID {
		t.Fatalf("prepared reference identity differs from the verified Artifact: inputs=%+v contract=%+v", request.Inputs, request.ImageContract)
	}
}

func TestPostgresInputPreparationFailureAdvancesJobVersion(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newInputPreparationIntegrationRepository(t, fixture)
	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		inputPreparationIntegrationCommand("idem-input-prep-version-failure-0001", 1),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	now := inputPreparationDatabaseNow(t, fixture)
	preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-failure", now)

	if err := repository.MarkFailed(context.Background(), inputprep.FailureRequest{
		Preparation: preparation,
		EventID:     ulid.Make().String(),

		Code:    "invalid_image",
		Message: "Input Artifact could not be materialized",
		Now:     now.Add(time.Millisecond),
	}); err != nil {
		t.Fatalf("MarkFailed() error = %v", err)
	}

	var jobStatus string
	var jobVersion int64
	err = fixture.pool.QueryRow(context.Background(), `SELECT jobs.status,
    jobs.version
FROM jobs
JOIN client_keys AS client
  ON client.tenant_id = jobs.tenant_id AND client.id = jobs.client_key_id
WHERE jobs.tenant_id = $1 AND jobs.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus, &jobVersion)
	if err != nil {
		t.Fatalf("read failed Input preparation version: %v", err)
	}
	if jobStatus != string(job.StatusFailed) || jobVersion != 2 {
		t.Fatalf("unexpected task state: %v %v ", jobStatus, jobVersion)
	}
}

func TestPostgresInputPreparationFailureMarksJobFailed(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository := newInputPreparationIntegrationRepository(t, fixture)

	created, err := fixture.module.CreateJob(
		context.Background(),
		fixture.client,
		inputPreparationIntegrationCommand("idem-input-prep-external-failure-0001", 1),
	)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	now := inputPreparationDatabaseNow(t, fixture)
	preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "worker-external-failure", now)

	if err := repository.MarkFailed(context.Background(), inputprep.FailureRequest{
		Preparation: preparation,
		EventID:     ulid.Make().String(),

		Code:    "invalid_image",
		Message: "Input Artifact could not be materialized",
		Now:     now.Add(time.Millisecond),
	}); err != nil {
		t.Fatalf("MarkFailed() error = %v", err)
	}

	var jobStatus string

	err = fixture.pool.QueryRow(context.Background(), `SELECT jobs.status
FROM jobs
JOIN client_keys AS client
  ON client.tenant_id = jobs.tenant_id AND client.id = jobs.client_key_id
WHERE jobs.tenant_id = $1 AND jobs.id = $2`, fixture.tenantID, jobID).Scan(&jobStatus)
	if err != nil {
		t.Fatalf("read failed Input preparation state: %v", err)
	}

	if jobStatus != string(job.StatusFailed) {
		t.Fatalf("unexpected task state: %v ", jobStatus)
	}
}

func newInputPreparationIntegrationRepository(t *testing.T, fixture integrationFixture) *InputPreparationRepository {
	t.Helper()
	repository, err := NewInputPreparationRepository(fixture.pool, InputPreparationRepositoryConfig{
		LockTimeout: 15 * time.Second, StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewInputPreparationRepository() error = %v", err)
	}
	return repository
}

func inputPreparationIntegrationCommand(idempotencyKey string, inputCount int) intake.CreateCommand {
	command := integrationCommand(idempotencyKey, "edit the remote images")
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.Inputs = make([]media.ArtifactReference, inputCount)
	command.InputPreparations = make([]intake.InputPreparationRequest, inputCount)
	for index := range inputCount {
		placeholder := fmt.Sprintf("pending_remote_%d", index)
		command.CanonicalRequest.Inputs[index] = media.ArtifactReference{ArtifactID: placeholder, SourceFormat: "URL"}
		if command.ClientProtocol.Protocol == "UNIFIED_ASYNC" {
			command.CanonicalRequest.Inputs[index].MediaType = "image/unknown"
		}
		command.InputPreparations[index] = intake.InputPreparationRequest{
			PlaceholderArtifactID: placeholder,
			SourceURL:             fmt.Sprintf("https://cdn.example.test/input-%d.png", index),
			DeclaredMediaType:     "image/png",
			Role:                  intake.InputPreparationRoleInput,
			Position:              index,
		}
	}
	return command
}

func claimInputPreparation(
	t *testing.T,
	repository *InputPreparationRepository,
	tenantID, jobID, owner string,
	now time.Time,
) inputprep.Preparation {
	t.Helper()
	preparation, found, err := repository.ClaimForJob(context.Background(), inputprep.ClaimRequest{
		TenantID:       tenantID,
		JobID:          jobID,
		LeaseOwner:     owner,
		LeaseExpiresAt: now.Add(time.Minute),
		Now:            now,
	})
	if err != nil {
		t.Fatalf("ClaimForJob() error = %v", err)
	}
	if !found {
		t.Fatal("ClaimForJob() found no preparation")
	}
	return preparation
}

func makeInputPreparationAvailable(
	t *testing.T,
	repository *InputPreparationRepository,
	preparation inputprep.Preparation,
	now time.Time,
) inputprep.Preparation {
	t.Helper()
	current, err := repository.StartTransfer(context.Background(), inputprep.TransitionRequest{
		Preparation: preparation,
		EventID:     ulid.Make().String(),
		Now:         now,
	})
	if err != nil {
		t.Fatalf("StartTransfer() error = %v", err)
	}
	checksum := sha256.Sum256([]byte(current.ArtifactID))
	current, err = repository.MarkVerifying(context.Background(), inputprep.MarkVerifyingRequest{
		TransitionRequest: inputprep.TransitionRequest{
			Preparation: current,
			EventID:     ulid.Make().String(),
			Now:         now.Add(time.Millisecond),
		},
		Stored: artifact.StoredObject{
			Key:            inputPreparationStagingKey(current),
			SizeBytes:      int64(len(current.ArtifactID)),
			ChecksumSHA256: checksum,
		},
	})
	if err != nil {
		t.Fatalf("MarkVerifying() error = %v", err)
	}
	current, err = repository.MarkAvailable(context.Background(), inputprep.MarkAvailableRequest{
		TransitionRequest: inputprep.TransitionRequest{
			Preparation: current,
			EventID:     ulid.Make().String(),
			Now:         now.Add(2 * time.Millisecond),
		},
		Metadata: artifact.VerifiedMetadata{MediaType: "image/png", Width: 8, Height: 8},
	})
	if err != nil {
		t.Fatalf("MarkAvailable() error = %v", err)
	}
	return current
}

func assertInputPreparationJobState(
	t *testing.T,
	fixture integrationFixture,
	jobID string,
	wantStatus job.Status,
	wantVersion, wantExecuteOutbox int64,
) {
	t.Helper()
	var status string
	var version, executeOutbox int64
	if err := fixture.pool.QueryRow(context.Background(), `
SELECT
    jobs.status,
    jobs.version,
    (SELECT count(*) FROM outbox_events AS outbox
     WHERE outbox.tenant_id = jobs.tenant_id
       AND outbox.aggregate_id = jobs.id
       AND outbox.action = 'EXECUTE')
FROM jobs
WHERE jobs.tenant_id = $1 AND jobs.id = $2`, fixture.tenantID, jobID).Scan(
		&status, &version, &executeOutbox,
	); err != nil {
		t.Fatalf("read Input preparation Job state: %v", err)
	}
	if status != string(wantStatus) || version != wantVersion || executeOutbox != wantExecuteOutbox {
		t.Fatalf("Job state = %s/%d with %d EXECUTE Outbox, want %s/%d/%d",
			status, version, executeOutbox, wantStatus, wantVersion, wantExecuteOutbox)
	}
}

func inputPreparationDatabaseNow(t *testing.T, fixture integrationFixture) time.Time {
	t.Helper()
	var now time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		t.Fatalf("read Input preparation database clock: %v", err)
	}
	return now.UTC()
}

func mustDatabaseID(t *testing.T, public, prefix string) string {
	t.Helper()
	value, err := databaseID(public, prefix)
	if err != nil {
		t.Fatalf("decode %s ID: %v", prefix, err)
	}
	return value
}
