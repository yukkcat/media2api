package unifiedasyncin_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
)

const (
	httpJobID      = "job_01J6FH8K9M7N2Q4R6S8T0V1W3X"
	httpArtifactID = "art_01J6FH8K9M7N2Q4R6S8T0V1W32"
)

func TestGetJobHTTPProjectsDurableClientSafeState(t *testing.T) {
	t.Parallel()

	payload := []byte("verified image bytes")
	artifact := controlledArtifact(payload)
	controller := &recordingJobController{
		job: jobcontrol.Job{
			Snapshot: controlledSnapshot(job.StatusSucceeded),
			Result: &media.Result{
				Artifacts:         []media.ArtifactResult{{ArtifactID: httpArtifactID, MediaType: "image/png", Width: 1, Height: 1, SizeBytes: int64(len(payload))}},
				RevisedPrompt:     "a revised prompt",
				ProviderRequestID: "sensitive-provider-request",
				ProviderTaskID:    "sensitive-provider-task",
				Warnings:          []string{"minor warning"},
			},
			Artifacts: []jobcontrol.Artifact{artifact},
		},
	}
	handler, client := newJobHTTPFixture(t, controller)

	response := performJobRequest(t, handler, http.MethodGet, "/v1/jobs/"+httpJobID, "m2a_live_jobs")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	var projected generated.Job
	if err := json.Unmarshal(response.Body.Bytes(), &projected); err != nil {
		t.Fatalf("decode Job: %v", err)
	}
	if projected.Id != httpJobID || projected.Status != generated.JobStatusSUCCEEDED || projected.StartedAt == nil || projected.CompletedAt == nil {
		t.Fatalf("projected Job = %+v", projected)
	}
	if projected.Result == nil || projected.Result.ArtifactCount != 1 || len(projected.Result.Artifacts) != 1 || projected.Result.RevisedPrompt == nil {
		t.Fatalf("projected Result = %+v", projected.Result)
	}
	output := projected.Result.Artifacts[0]
	if output.Kind != generated.ArtifactKind("output") || output.ChecksumSha256 == nil || *output.ChecksumSha256 != hex.EncodeToString(artifact.ChecksumSHA256[:]) {
		t.Fatalf("projected Artifact = %+v", output)
	}
	wantProtocol := intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
	if !reflect.DeepEqual(controller.getClient, client) || controller.getProtocol != wantProtocol || controller.getJobID != httpJobID {
		t.Fatalf("GetJob scope = client %+v protocol %+v Job %q", controller.getClient, controller.getProtocol, controller.getJobID)
	}
	for _, secret := range []string{
		artifact.TenantID, artifact.JobID + "-internal", artifact.Store, artifact.ObjectKey,
		"sensitive-provider-request", "sensitive-provider-task",
	} {
		if secret != "" && strings.Contains(response.Body.String(), secret) {
			t.Fatalf("response exposed internal value %q: %s", secret, response.Body.String())
		}
	}
}

func TestGetJobHTTPReturnsExecutionStateAndOutput(t *testing.T) {
	t.Parallel()

	snapshot := controlledSnapshot(job.StatusQueued)

	controller := &recordingJobController{job: jobcontrol.Job{Snapshot: snapshot}}
	handler, _ := newJobHTTPFixture(t, controller)

	response := performJobRequest(t, handler, http.MethodGet, "/v1/jobs/"+httpJobID, "m2a_live_jobs")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	var projected generated.Job
	if err := json.Unmarshal(response.Body.Bytes(), &projected); err != nil {
		t.Fatalf("decode External Job: %v", err)
	}
}

func TestListJobArtifactsHTTPProjectsMetadataAndBase64(t *testing.T) {
	t.Parallel()

	payload := []byte("image")
	tests := []struct {
		name       string
		projection string
		bytes      []byte
	}{
		{name: "metadata", projection: "metadata"},
		{name: "base64", projection: "base64", bytes: payload},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			artifact := controlledArtifact(payload)
			artifact.Bytes = append([]byte(nil), test.bytes...)
			if test.bytes == nil {
				artifact.Bytes = nil
			}
			controller := &recordingJobController{artifacts: []jobcontrol.Artifact{artifact}}
			handler, client := newJobHTTPFixture(t, controller)

			response := performJobRequest(t, handler, http.MethodGet, "/v1/jobs/"+httpJobID+"/artifacts?projection="+test.projection, "m2a_live_jobs")
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
			}
			var projected generated.ListJobArtifacts200JSONResponse
			if err := json.Unmarshal(response.Body.Bytes(), &projected); err != nil {
				t.Fatalf("decode Artifact list: %v", err)
			}
			if projected.Object != "list" || len(projected.Data) != 1 || projected.Data[0].Kind != generated.ArtifactKind("output") {
				t.Fatalf("projected Artifact list = %+v", projected)
			}
			if !bytes.Equal(dereferenceBytes(projected.Data[0].B64Json), test.bytes) {
				t.Fatalf("projected bytes = %q, want %q", dereferenceBytes(projected.Data[0].B64Json), test.bytes)
			}
			wantProtocol := intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
			if !reflect.DeepEqual(controller.listClient, client) || controller.listProtocol != wantProtocol || controller.listJobID != httpJobID || controller.projection != jobcontrol.Projection(test.projection) {
				t.Fatalf("ListArtifacts scope = client %+v protocol %+v Job %q projection %q", controller.listClient, controller.listProtocol, controller.listJobID, controller.projection)
			}
			if strings.Contains(response.Body.String(), artifact.ObjectKey) || strings.Contains(response.Body.String(), artifact.Store) {
				t.Fatalf("response exposed storage identity: %s", response.Body.String())
			}
		})
	}
}

func TestExternalArtifactURLReportsOnlyKnownMetadata(t *testing.T) {
	const raw = "https://cdn.example.com/image.png?sig=x%2Fy"
	artifact := jobcontrol.Artifact{ID: httpArtifactID, Kind: "OUTPUT", External: true, ContentStatus: "EXTERNAL", MediaType: "image/png", URL: raw, CreatedAt: time.Now()}
	handler, _ := newJobHTTPFixture(t, &recordingJobController{artifacts: []jobcontrol.Artifact{artifact}})
	response := performJobRequest(t, handler, http.MethodGet, "/v1/jobs/"+httpJobID+"/artifacts?projection=url", "m2a_live_jobs")
	var body generated.ListJobArtifacts200JSONResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || len(body.Data) != 1 {
		t.Fatalf("invalid external artifact response: HTTP %d", response.Code)
	}
	a := body.Data[0]
	if a.ContentStatus != generated.ArtifactContentStatusEXTERNAL || a.Url == nil || *a.Url != raw || a.SizeBytes != nil || a.RetentionStatus != nil || a.UrlExpiresAt != nil || a.B64Json != nil {
		t.Fatal("expected original URL without inferred storage or image metadata")
	}
}

func TestListJobArtifactsHTTPReleasesProjectionAfterResponseWrite(t *testing.T) {
	t.Parallel()

	releaseCalls := 0
	controller := &recordingJobController{
		artifacts: []jobcontrol.Artifact{controlledArtifact([]byte("image"))},
		listRelease: func() {
			releaseCalls++
		},
	}
	handler, _ := newJobHTTPFixture(t, controller)

	response := performJobRequest(t, handler, http.MethodGet, "/v1/jobs/"+httpJobID+"/artifacts?projection=metadata", "m2a_live_jobs")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if releaseCalls != 1 {
		t.Fatalf("projection release calls = %d, want 1", releaseCalls)
	}
}

func TestCancelJobHTTPReturnsDurableState(t *testing.T) {
	t.Parallel()

	snapshot := controlledSnapshot(job.StatusCanceled)
	snapshot.CancelRequested = true

	controller := &recordingJobController{cancelJob: jobcontrol.Job{Snapshot: snapshot}}
	handler, client := newJobHTTPFixture(t, controller)

	response := performJobRequest(t, handler, http.MethodPost, "/v1/jobs/"+httpJobID+"/cancel", "m2a_live_jobs")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	var projected generated.Job
	if err := json.Unmarshal(response.Body.Bytes(), &projected); err != nil {
		t.Fatalf("decode canceled Job: %v", err)
	}
	if projected.Status != generated.JobStatusCANCELED || !projected.CancelRequested {
		t.Fatalf("canceled Job = %+v", projected)
	}
	wantProtocol := intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
	if !reflect.DeepEqual(controller.cancelClient, client) || controller.cancelProtocol != wantProtocol || controller.cancelJobID != httpJobID {
		t.Fatalf("CancelJob scope = client %+v protocol %+v Job %q", controller.cancelClient, controller.cancelProtocol, controller.cancelJobID)
	}
}

func TestJobControlHTTPErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		path       string
		controller *recordingJobController
		status     int
		code       string
	}{
		{name: "query not found", method: http.MethodGet, path: "/v1/jobs/" + httpJobID, controller: &recordingJobController{getErr: jobcontrol.ErrNotFound}, status: http.StatusNotFound, code: "job_not_found"},
		{name: "cancel not found", method: http.MethodPost, path: "/v1/jobs/" + httpJobID + "/cancel", controller: &recordingJobController{cancelErr: jobcontrol.ErrNotFound}, status: http.StatusNotFound, code: "job_not_found"},
		{name: "artifacts not found", method: http.MethodGet, path: "/v1/jobs/" + httpJobID + "/artifacts?projection=metadata", controller: &recordingJobController{listErr: jobcontrol.ErrNotFound}, status: http.StatusNotFound, code: "job_not_found"},
		{name: "base64 too large", method: http.MethodGet, path: "/v1/jobs/" + httpJobID + "/artifacts?projection=base64", controller: &recordingJobController{listErr: jobcontrol.ErrProjectionTooLarge}, status: http.StatusRequestEntityTooLarge, code: "artifact_projection_too_large"},
		{name: "object unavailable", method: http.MethodGet, path: "/v1/jobs/" + httpJobID + "/artifacts?projection=base64", controller: &recordingJobController{listErr: jobcontrol.ErrProjectionUnavailable}, status: http.StatusServiceUnavailable, code: "artifact_projection_unavailable"},
		{name: "default URL unavailable", method: http.MethodGet, path: "/v1/jobs/" + httpJobID + "/artifacts", controller: &recordingJobController{listErr: jobcontrol.ErrURLProjectionUnavailable}, status: http.StatusServiceUnavailable, code: "artifact_projection_unavailable"},
		{name: "query failure", method: http.MethodGet, path: "/v1/jobs/" + httpJobID, controller: &recordingJobController{getErr: errors.New("database failed")}, status: http.StatusInternalServerError, code: "internal_error"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			handler, _ := newJobHTTPFixture(t, test.controller)
			response := performJobRequest(t, handler, test.method, test.path, "m2a_live_jobs")
			assertAPIError(t, response, test.status, test.code)
			if test.status == http.StatusServiceUnavailable && response.Header().Get("Retry-After") != "5" {
				t.Fatalf("Retry-After = %q, want 5", response.Header().Get("Retry-After"))
			}
		})
	}
}

func controlledSnapshot(status job.Status) intake.JobSnapshot {
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	return intake.JobSnapshot{
		ID:          httpJobID,
		TenantID:    "ten_01J6FH8K9M7N2Q4R6S8T0V1W3Y",
		ClientKeyID: "ck_01J6FH8K9M7N2Q4R6S8T0V1W3Z",

		CanonicalRequest: media.Request{
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
		},
		Metadata: map[string]string{"source": "test"},
		Status:   status,

		StartedAt:   now.Add(-time.Minute),
		CompletedAt: now,
		CreatedAt:   now.Add(-2 * time.Minute),
		UpdatedAt:   now,
	}
}

func controlledArtifact(payload []byte) jobcontrol.Artifact {
	return jobcontrol.Artifact{
		ID:              httpArtifactID,
		TenantID:        "sensitive-tenant",
		JobID:           httpJobID + "-internal",
		Kind:            "OUTPUT",
		ContentStatus:   "AVAILABLE",
		RetentionStatus: "RETAINED",
		Store:           "sensitive-local-store",
		ObjectKey:       "sensitive/objects/result.png",
		MediaType:       "image/png",
		SizeBytes:       int64(len(payload)),
		ChecksumSHA256:  sha256.Sum256(payload),
		Width:           1,
		Height:          1,
		CreatedAt:       time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC),
	}
}

func newJobHTTPFixture(t *testing.T, controller *recordingJobController) (http.Handler, intake.AuthenticatedClient) {
	t.Helper()
	client := intake.AuthenticatedClient{
		TenantID:    "ten_01J6FH8K9M7N2Q4R6S8T0V1W3Y",
		ClientKeyID: "ck_01J6FH8K9M7N2Q4R6S8T0V1W3Z",
	}
	authenticator := unifiedasyncin.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "m2a_live_jobs" {
			return intake.AuthenticatedClient{}, unifiedasyncin.ErrInvalidClientKey
		}
		return client, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	apiHandler, err := unifiedasyncin.NewHandler(staticCreator{}, controller, authenticator, logger)
	if err != nil {
		t.Fatalf("new Unified Async handler: %v", err)
	}
	return httpserver.NewHandler("test-version", apiHandler), client
}

func performJobRequest(t *testing.T, handler http.Handler, method, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func dereferenceBytes(value *[]byte) []byte {
	if value == nil {
		return nil
	}
	return *value
}

type staticCreator struct{}

func (staticCreator) CreateJob(context.Context, intake.AuthenticatedClient, intake.CreateCommand) (intake.CreateResult, error) {
	return intake.CreateResult{}, errors.New("unexpected CreateJob call")
}

type recordingJobController struct {
	job         jobcontrol.Job
	cancelJob   jobcontrol.Job
	artifacts   []jobcontrol.Artifact
	getErr      error
	listErr     error
	cancelErr   error
	listRelease func()

	getClient      intake.AuthenticatedClient
	listClient     intake.AuthenticatedClient
	cancelClient   intake.AuthenticatedClient
	getProtocol    intake.ClientProtocolIdentity
	listProtocol   intake.ClientProtocolIdentity
	cancelProtocol intake.ClientProtocolIdentity
	getJobID       string
	listJobID      string
	cancelJobID    string
	projection     jobcontrol.Projection
}

func (controller *recordingJobController) GetJob(_ context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	controller.getClient = client
	controller.getProtocol = clientProtocol
	controller.getJobID = jobID
	return controller.job, controller.getErr
}

func (controller *recordingJobController) ListArtifacts(_ context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	controller.listClient = client
	controller.listProtocol = clientProtocol
	controller.listJobID = jobID
	controller.projection = projection
	return jobcontrol.NewArtifactProjectionResult(controller.artifacts, controller.listRelease), controller.listErr
}

func (controller *recordingJobController) CancelJob(_ context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	controller.cancelClient = client
	controller.cancelProtocol = clientProtocol
	controller.cancelJobID = jobID
	return controller.cancelJob, controller.cancelErr
}
