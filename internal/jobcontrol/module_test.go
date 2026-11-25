package jobcontrol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	artifactstore "github.com/yukkcat/media2api/internal/artifact"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestGetJobProjectsOnlyClientSafeFailure(t *testing.T) {
	repository := &recordingRepository{
		job: Job{
			Snapshot: validSnapshot(job.StatusFailed),
			Failure: &FailureEvidence{
				Class:     "transport",
				Retryable: true,
			},
		},
	}
	module := newTestModule(t, repository, &recordingObjects{})

	result, err := module.GetJob(context.Background(), testClient(), testClientProtocol(), testJobID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if result.Error == nil || result.Error.Code != "upstream_transport_failed" {
		t.Fatalf("GetJob() public error = %#v", result.Error)
	}
	if result.Error.Type != "provider_error" || !result.Error.Retryable {
		t.Fatalf("GetJob() public error classification = %#v", result.Error)
	}
}

func TestGetJobIdentifiesGeneratedImageTransferFailureWithoutExposingSource(t *testing.T) {
	repository := &recordingRepository{job: Job{
		Snapshot: validSnapshot(job.StatusFailed),
		Failure: &FailureEvidence{
			Class: "internal", Code: execution.CompletionTransferFailureCode,
			Message: "download https://images.example.com/private/image.png?signature=secret-token failed",
		},
	}}
	module := newTestModule(t, repository, &recordingObjects{})
	result, err := module.GetJob(context.Background(), testClient(), testClientProtocol(), testJobID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Error == nil || result.Error.Code != execution.CompletionTransferFailureCode ||
		result.Error.Type != "server_error" || result.Error.Retryable ||
		result.Error.Message != "The generated image could not be retrieved or saved; check media download connectivity and storage" {
		t.Fatalf("GetJob() transfer failure = %#v", result.Error)
	}
}

func TestGetJobProjectsStableCapabilityRejection(t *testing.T) {
	repository := &recordingRepository{job: Job{
		Snapshot: validSnapshot(job.StatusFailed),
		Failure: &FailureEvidence{
			Class: "invalid_request", Code: "unsupported_provider_capability", Param: "output.width",
			Message: "The selected Provider Route cannot preserve exact output dimensions",
		},
	}}
	module := newTestModule(t, repository, &recordingObjects{})

	result, err := module.GetJob(context.Background(), testClient(), testClientProtocol(), testJobID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if result.Error == nil || result.Error.Code != "unsupported_provider_capability" ||
		result.Error.Param != "output.width" || result.Error.Type != "invalid_request_error" ||
		result.Error.Retryable {
		t.Fatalf("GetJob() capability error = %#v", result.Error)
	}
}

func TestListArtifactsMetadataDoesNotReadObjectBytes(t *testing.T) {
	payload := []byte("image")
	repository := &recordingRepository{artifacts: []Artifact{validArtifact(payload)}}
	objects := &recordingObjects{values: map[string][]byte{"objects/result.png": payload}}
	module := newTestModule(t, repository, objects)

	projection, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionMetadata)
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	defer projection.Release()
	artifacts := projection.Artifacts
	if objects.opens != 0 || len(artifacts) != 1 || len(artifacts[0].Bytes) != 0 {
		t.Fatalf("metadata projection = %#v, opens = %d", artifacts, objects.opens)
	}
}

func TestListArtifactsBase64ReadsBoundedVerifiedBytes(t *testing.T) {
	payload := []byte("verified image bytes")
	artifact := validArtifact(payload)
	repository := &recordingRepository{artifacts: []Artifact{artifact}}
	objects := &recordingObjects{values: map[string][]byte{artifact.ObjectKey: payload}}
	module := newTestModule(t, repository, objects)

	projection, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	defer projection.Release()
	artifacts := projection.Artifacts
	if len(artifacts) != 1 || !bytes.Equal(artifacts[0].Bytes, payload) || objects.opens != 1 {
		t.Fatalf("base64 projection = %#v, opens = %d", artifacts, objects.opens)
	}
}

func TestListArtifactsURLSignsAvailableArtifactsWithoutReadingBytes(t *testing.T) {
	payload := []byte("verified image bytes")
	artifact := validArtifact(payload)
	signer := &recordingURLSigner{projection: artifactstore.SignedURL{
		URL:       "https://cdn.example.test/private/result.png?signature=redacted",
		ExpiresAt: fixedClock{}.Now().Add(15 * time.Minute),
	}}
	repository := &recordingRepository{artifacts: []Artifact{artifact}}
	objects := &recordingObjects{values: map[string][]byte{artifact.ObjectKey: payload}}
	module, err := NewModule(repository, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName: "local", URLSigner: signer, SignedURLTTL: 15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	projection, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
	if err != nil {
		t.Fatalf("ListArtifacts(url) error = %v", err)
	}
	defer projection.Release()
	if len(projection.Artifacts) != 1 || projection.Artifacts[0].URL != signer.projection.URL ||
		!projection.Artifacts[0].URLExpiresAt.Equal(signer.projection.ExpiresAt) || objects.opens != 0 {
		t.Fatalf("URL projection = %#v, opens = %d", projection.Artifacts, objects.opens)
	}
	if signer.key != artifact.ObjectKey || signer.ttl != 15*time.Minute {
		t.Fatalf("signer request = key %q ttl %s", signer.key, signer.ttl)
	}
}

func TestListArtifactsURLUsesRuntimeTTLResolver(t *testing.T) {
	payload := []byte("verified image bytes")
	artifact := validArtifact(payload)
	signer := &recordingURLSigner{projection: artifactstore.SignedURL{
		URL:       "https://cdn.example.test/private/result.png?signature=redacted",
		ExpiresAt: fixedClock{}.Now().Add(2 * time.Minute),
	}}
	resolverCalls := 0
	module, err := NewModule(&recordingRepository{artifacts: []Artifact{artifact}}, &recordingObjects{values: map[string][]byte{artifact.ObjectKey: payload}}, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName: "local", URLSigner: signer, SignedURLTTL: 15 * time.Minute,
		SignedURLTTLResolver: func(context.Context) (time.Duration, error) {
			resolverCalls++
			return 2 * time.Minute, nil
		},
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	projection, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
	if err != nil {
		t.Fatalf("ListArtifacts(url) error = %v", err)
	}
	defer projection.Release()
	if resolverCalls != 1 || signer.ttl != 2*time.Minute {
		t.Fatalf("runtime TTL = %s, resolver calls = %d; want 2m and one call", signer.ttl, resolverCalls)
	}
}

func TestListArtifactsURLRequiresSigner(t *testing.T) {
	payload := []byte("image")
	repository := &recordingRepository{artifacts: []Artifact{validArtifact(payload)}}
	module := newTestModule(t, repository, &recordingObjects{})

	_, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
	if !errors.Is(err, ErrURLProjectionUnavailable) {
		t.Fatalf("ListArtifacts(url) error = %v, want unavailable", err)
	}
}

func TestListArtifactsURLCapsLifetimeToTemporaryArtifact(t *testing.T) {
	for _, remaining := range []time.Duration{2 * time.Minute, 30 * time.Minute} {
		t.Run(remaining.String(), func(t *testing.T) {
			payload := []byte("temporary image")
			artifact := validArtifact(payload)
			artifact.ExpiresAt = fixedClock{}.Now().Add(remaining)
			signer := &recordingURLSigner{projection: artifactstore.SignedURL{
				URL: "https://cdn.example.test/image?signature=redacted", ExpiresAt: fixedClock{}.Now().Add(15 * time.Minute),
			}}
			module, err := NewModule(&recordingRepository{artifacts: []Artifact{artifact}}, &recordingObjects{}, &testkit.SequenceIDs{}, fixedClock{}, Config{
				ObjectStoreName: "local", URLSigner: signer, SignedURLTTL: 15 * time.Minute,
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
			if err != nil {
				t.Fatal(err)
			}
			defer result.Release()
			wantTTL := min(remaining, 15*time.Minute)
			if signer.ttl != wantTTL || !result.Artifacts[0].URLExpiresAt.Equal(fixedClock{}.Now().Add(wantTTL)) {
				t.Fatalf("URL exceeded retention: ttl=%s expiry=%v", signer.ttl, result.Artifacts[0].URLExpiresAt)
			}
		})
	}
}

func TestListArtifactsURLRejectsExpiredTemporaryArtifactBeforeSigning(t *testing.T) {
	for _, remaining := range []time.Duration{-time.Second, 0, time.Millisecond} {
		t.Run(remaining.String(), func(t *testing.T) {
			artifact := validArtifact([]byte("expired"))
			artifact.ExpiresAt = fixedClock{}.Now().Add(remaining)
			signer := &recordingURLSigner{}
			module, err := NewModule(&recordingRepository{artifacts: []Artifact{artifact}}, &recordingObjects{}, &testkit.SequenceIDs{}, fixedClock{}, Config{
				ObjectStoreName: "local", URLSigner: signer,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL); !errors.Is(err, ErrURLProjectionUnavailable) {
				t.Fatalf("expired projection error = %v", err)
			}
			if signer.key != "" {
				t.Fatal("signed an expired temporary result")
			}
		})
	}
}

func TestListArtifactsBase64RejectsExpiredTemporaryArtifactBeforeOpening(t *testing.T) {
	for _, remaining := range []time.Duration{-time.Second, 0} {
		t.Run(remaining.String(), func(t *testing.T) {
			value := validArtifact([]byte("expired"))
			value.ExpiresAt = fixedClock{}.Now().Add(remaining)
			objects := &recordingObjects{}
			module, err := NewModule(&recordingRepository{artifacts: []Artifact{value}}, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{ObjectStoreName: "local"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
				t.Fatalf("expired Base64 projection error = %v", err)
			}
			if objects.opens != 0 {
				t.Fatal("opened an expired temporary result")
			}
		})
	}
}

func TestListArtifactsURLRejectsInvalidSignerProjection(t *testing.T) {
	payload := []byte("image")
	repository := &recordingRepository{artifacts: []Artifact{validArtifact(payload)}}
	signer := &recordingURLSigner{projection: artifactstore.SignedURL{ExpiresAt: fixedClock{}.Now().Add(time.Minute)}}
	module, err := NewModule(repository, &recordingObjects{}, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName: "local", URLSigner: signer,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	_, err = module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
	if !errors.Is(err, ErrURLProjectionUnavailable) {
		t.Fatalf("ListArtifacts(invalid url) error = %v, want unavailable", err)
	}
}

func TestListArtifactsRejectsOversizeBeforeObjectRead(t *testing.T) {
	artifact := validArtifact([]byte("large"))
	artifact.SizeBytes = 9
	repository := &recordingRepository{artifacts: []Artifact{artifact}}
	objects := &recordingObjects{}
	module, err := NewModule(repository, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName:        "local",
		MaxBase64ArtifactBytes: 8,
		MaxBase64TotalBytes:    16,
		MaxBase64InFlightBytes: 16,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	_, err = module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if !errors.Is(err, ErrProjectionTooLarge) || objects.opens != 0 {
		t.Fatalf("ListArtifacts() error = %v, opens = %d", err, objects.opens)
	}
}

func TestListArtifactsBase64HoldsProcessBudgetUntilReleased(t *testing.T) {
	payload := []byte("12345678")
	artifact := validArtifact(payload)
	repository := &recordingRepository{artifacts: []Artifact{artifact}}
	objects := &recordingObjects{values: map[string][]byte{artifact.ObjectKey: payload}}
	module, err := NewModule(repository, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName:        "local",
		MaxBase64ArtifactBytes: int64(len(payload)),
		MaxBase64TotalBytes:    int64(len(payload)),
		MaxBase64InFlightBytes: int64(len(payload)),
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	first, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatalf("first ListArtifacts() error = %v", err)
	}
	if _, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
		first.Release()
		t.Fatalf("concurrent ListArtifacts() error = %v, want temporary unavailability", err)
	}

	first.Release()
	first.Release()
	second, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatalf("ListArtifacts() after Release error = %v", err)
	}
	second.Release()
	if objects.opens != 2 {
		t.Fatalf("object opens = %d, want 2 successful projections", objects.opens)
	}
}

func TestListArtifactsRejectsChecksumMismatch(t *testing.T) {
	artifact := validArtifact([]byte("expected"))
	repository := &recordingRepository{artifacts: []Artifact{artifact}}
	objects := &recordingObjects{values: map[string][]byte{artifact.ObjectKey: []byte("different")}}
	module, err := NewModule(repository, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{
		ObjectStoreName:        "local",
		MaxBase64ArtifactBytes: artifact.SizeBytes,
		MaxBase64TotalBytes:    artifact.SizeBytes,
		MaxBase64InFlightBytes: artifact.SizeBytes,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	_, err = module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if !errors.Is(err, ErrProjectionUnavailable) {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	objects.values[artifact.ObjectKey] = []byte("expected")
	projection, err := module.ListArtifacts(context.Background(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatalf("ListArtifacts() after failed materialization error = %v", err)
	}
	projection.Release()
}

func TestCancelJobPassesScopedClientAndReturnsDurableState(t *testing.T) {
	repository := &recordingRepository{job: Job{Snapshot: validSnapshot(job.StatusQueued)}}
	module := newTestModule(t, repository, &recordingObjects{})
	client := testClient()

	result, err := module.CancelJob(context.Background(), client, testClientProtocol(), testJobID)
	if err != nil {
		t.Fatalf("CancelJob() error = %v", err)
	}
	if !reflect.DeepEqual(repository.cancel.Client, client) || repository.cancel.ClientProtocol != testClientProtocol() || repository.cancel.JobID != testJobID {
		t.Fatalf("Cancel() request = %#v", repository.cancel)
	}
	if repository.cancel.JobEventID == "" || repository.cancel.OutboxID == "" {
		t.Fatalf("Cancel() identities = %#v", repository.cancel)
	}
	if result.Snapshot.Status != job.StatusCanceled || !result.Snapshot.CancelRequested {
		t.Fatalf("CancelJob() result = %#v", result.Snapshot)
	}
}

func newTestModule(t *testing.T, repository Repository, objects ObjectReader) *Module {
	t.Helper()
	module, err := NewModule(repository, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

const testJobID = "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"

func testClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID:    "ten_01J6FH8K9M7N2Q4R6S8T0V1W3Y",
		ClientKeyID: "ck_01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	}
}

func testClientProtocol() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "test-client/v1"}
}

func validSnapshot(status job.Status) intake.JobSnapshot {
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	snapshot := intake.JobSnapshot{
		ID:             testJobID,
		TenantID:       testClient().TenantID,
		ClientKeyID:    testClient().ClientKeyID,
		ClientProtocol: testClientProtocol(),

		Status:  status,
		Version: 1,
		CanonicalRequest: media.Request{
			RequestID:     "req_01J6FH8K9M7N2Q4R6S8T0V1W31",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
			Prompt:        "test",
			Output:        media.OutputOptions{Count: 1},
		},

		CreatedAt: now,
		UpdatedAt: now,
	}
	if status.IsTerminal() {
		snapshot.CompletedAt = now
	}
	return snapshot
}

func validArtifact(payload []byte) Artifact {
	return Artifact{
		ID:              "art_01J6FH8K9M7N2Q4R6S8T0V1W32",
		TenantID:        testClient().TenantID,
		JobID:           testJobID,
		Kind:            "OUTPUT",
		ContentStatus:   "AVAILABLE",
		RetentionStatus: "RETAINED",
		Store:           "local",
		ObjectKey:       "objects/result.png",
		MediaType:       "image/png",
		SizeBytes:       int64(len(payload)),
		ChecksumSHA256:  sha256.Sum256(payload),
		Width:           1,
		Height:          1,
		CreatedAt:       time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC),
	}
}

type recordingRepository struct {
	job       Job
	artifacts []Artifact
	cancel    CancelRequest
}

func (repository *recordingRepository) GetJob(_ context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (Job, error) {
	if repository.job.Snapshot.TenantID != "" &&
		(client.TenantID != repository.job.Snapshot.TenantID || client.ClientKeyID != repository.job.Snapshot.ClientKeyID) {
		return Job{}, ErrNotFound
	}
	if repository.job.Snapshot.ID != "" && jobID != repository.job.Snapshot.ID {
		return Job{}, ErrNotFound
	}
	if repository.job.Snapshot.ClientProtocol != (intake.ClientProtocolIdentity{}) && clientProtocol != repository.job.Snapshot.ClientProtocol {
		return Job{}, ErrNotFound
	}
	return cloneJob(repository.job), nil
}

func (repository *recordingRepository) ListArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) ([]Artifact, error) {
	return cloneArtifacts(repository.artifacts), nil
}

func (repository *recordingRepository) ListProjectedArtifacts(ctx context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string, p Projection) ([]Artifact, Projection, error) {
	items, err := repository.ListArtifacts(ctx, client, protocol, jobID)
	return items, p, err
}

func (repository *recordingRepository) Cancel(_ context.Context, request CancelRequest) error {
	repository.cancel = request
	repository.job.Snapshot.Status = job.StatusCanceled
	repository.job.Snapshot.CancelRequested = true
	repository.job.Snapshot.CompletedAt = request.Now
	return nil
}

type recordingObjects struct {
	values map[string][]byte
	opens  int
}

type recordingURLSigner struct {
	projection artifactstore.SignedURL
	key        string
	ttl        time.Duration
}

func (signer *recordingURLSigner) PresignGet(_ context.Context, key string, ttl time.Duration) (artifactstore.SignedURL, error) {
	signer.key = key
	signer.ttl = ttl
	return signer.projection, nil
}

func (objects *recordingObjects) Open(_ context.Context, key string) (io.ReadCloser, error) {
	objects.opens++
	payload, found := objects.values[key]
	if !found {
		return nil, errors.New("object not found")
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

type fixedClock struct{}

func (fixedClock) Now() time.Time {
	return time.Date(2026, 8, 31, 13, 0, 0, 0, time.UTC)
}
