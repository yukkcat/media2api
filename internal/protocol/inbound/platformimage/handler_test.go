package platformimage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestReferenceFailurePreservesClientStatusAndHidesStorageEvidence(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid", &artifactingress.Fault{Kind: artifactingress.FaultBadRequest, Message: "Invalid image input"}, 400, "invalid_image_input"},
		{"too large", &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Message: "Image exceeds the byte limit"}, 413, "request_too_large"},
		{"replay conflict", &artifactingress.Fault{Kind: artifactingress.FaultConflict, Message: "Image input changed on replay"}, 409, "artifact_ingress_conflict"},
		{"expired fault", &artifactingress.Fault{Kind: artifactingress.FaultExpired, Message: "Image input session expired"}, 409, "artifact_ingress_conflict"},
		{"expired sentinel", artifactingress.ErrExpired, 409, "artifact_ingress_expired"},
		{"unrecognised image", &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Message: "Image could not be decoded"}, 422, "invalid_image_input"},
		{"storage failure", &artifactingress.Fault{Kind: artifactingress.FaultUnavailable, Message: "private-bucket/internal-storage-key", Cause: errors.New("private-bucket/internal-storage-key")}, 503, "artifact_ingress_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			writeFailure(recorder, httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil), fmt.Errorf("prepare reference: %w", test.err))
			var body struct {
				Error struct {
					Code      string `json:"code"`
					Message   string `json:"message"`
					Retryable bool   `json:"retryable"`
				} `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != test.status || body.Error.Code != test.code {
				t.Fatalf("response = %d %s; want %d %s", recorder.Code, recorder.Body.String(), test.status, test.code)
			}
			if body.Error.Retryable != (test.status >= 500) || (recorder.Header().Get("Retry-After") != "") != body.Error.Retryable {
				t.Fatalf("retry metadata = %s %+v", recorder.Header().Get("Retry-After"), body.Error)
			}
			if body.Error.Message == "" || strings.Contains(recorder.Body.String(), "private-bucket") {
				t.Fatalf("unsafe or empty error response: %s", recorder.Body.String())
			}
		})
	}
}

func TestRenderPendingCanceledAndFailedJobs(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		status      job.Status
		publicError *jobcontrol.PublicError
		httpStatus  int
		state       string
		errorCode   string
		retryable   bool
	}{
		{name: "pending", status: job.StatusProviderPending, httpStatus: http.StatusAccepted, state: "pending", retryable: true},
		{name: "cancel requested", status: job.StatusCancelRequested, httpStatus: http.StatusAccepted, state: "pending", retryable: true},
		{name: "canceled", status: job.StatusCanceled, httpStatus: http.StatusOK, state: "canceled"},
		{name: "mapped failure", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: 429, Code: "upstream_busy", Message: "Image service is busy", Retryable: true}, httpStatus: 429, errorCode: "upstream_busy", retryable: true},
		{name: "upstream forbidden", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: http.StatusForbidden, Code: "provider_forbidden", Message: "Provider rejected the request"}, httpStatus: http.StatusForbidden, errorCode: "provider_forbidden"},
		{name: "upstream not found", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: http.StatusNotFound, Code: "provider_not_found", Message: "Provider route was not found"}, httpStatus: http.StatusNotFound, errorCode: "provider_not_found"},
		{name: "upstream unsupported media type", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: http.StatusUnsupportedMediaType, Code: "provider_content_type", Message: "Provider rejected the content type"}, httpStatus: http.StatusUnsupportedMediaType, errorCode: "provider_content_type"},
		{name: "upstream unprocessable", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: http.StatusUnprocessableEntity, Code: "provider_unprocessable", Message: "Provider could not process the request"}, httpStatus: http.StatusUnprocessableEntity, errorCode: "provider_unprocessable"},
		{name: "upstream timeout", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: http.StatusGatewayTimeout, Code: "provider_timeout", Message: "Provider timed out", Retryable: true}, httpStatus: http.StatusGatewayTimeout, errorCode: "provider_timeout", retryable: true},
		{name: "unmapped failure", status: job.StatusFailed, httpStatus: http.StatusBadGateway, errorCode: "media_execution_failed"},
		{name: "invalid mapped status", status: job.StatusFailed, publicError: &jobcontrol.PublicError{Status: 200, Code: "unsafe", Message: "private-upstream-detail"}, httpStatus: http.StatusBadGateway, errorCode: "media_execution_failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Non-successful Jobs must not reserve image projection resources.
			handler := &Handler{}
			current := jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job-1", Status: test.status}, Error: test.publicError}
			recorder := httptest.NewRecorder()
			handler.render(recorder, httptest.NewRequest(http.MethodGet, "/v1/images/jobs/job-1", nil), intake.AuthenticatedClient{}, current, intake.DeliveryURL)
			var body struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Error  struct {
					Code      string `json:"code"`
					Message   string `json:"message"`
					Retryable bool   `json:"retryable"`
				} `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != test.httpStatus || body.Status != test.state || body.Error.Code != test.errorCode {
				t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
			}
			if test.state != "" && body.ID != "job-1" {
				t.Fatalf("task identity lost: %s", recorder.Body.String())
			}
			if (recorder.Header().Get("Retry-After") != "") != test.retryable ||
				(test.errorCode != "" && body.Error.Retryable != test.retryable) {
				t.Fatalf("retry metadata = %s %s", recorder.Header().Get("Retry-After"), recorder.Body.String())
			}
			if strings.Contains(recorder.Body.String(), "private-upstream-detail") {
				t.Fatal("invalid error mapping exposed upstream detail")
			}
		})
	}
}

func TestRenderImagesUsesFrozenDeliveryPolicyAndReleasesProjection(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		delivery   intake.Delivery
		policy     string
		projection jobcontrol.Projection
	}{
		{"URL requested", intake.DeliveryURL, "", jobcontrol.ProjectionURL},
		{"Base64 requested", intake.DeliveryBase64, "", jobcontrol.ProjectionBase64},
		{"channel forces URL", intake.DeliveryBase64, "FORCE_URL", jobcontrol.ProjectionURL},
		{"channel forces Base64", intake.DeliveryURL, "FORCE_BASE64", jobcontrol.ProjectionBase64},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
			principal := intake.AuthenticatedClient{TenantID: "tenant-1", ClientKeyID: "key-1"}
			current := jobcontrol.Job{
				Snapshot:    intake.JobSnapshot{ID: "job-1", Status: job.StatusSucceeded, CompletedAt: now, CanonicalRequest: media.Request{PublicModelID: "gpt-image-2"}},
				MediaPolicy: channelpolicy.Media{Delivery: test.policy},
			}
			recorder := httptest.NewRecorder()
			calls, releases := 0, 0
			handler := &Handler{controller: renderController{list: func(_ context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
				calls++
				if client.TenantID != principal.TenantID || client.ClientKeyID != principal.ClientKeyID || protocol != identity() || jobID != "job-1" || projection != test.projection {
					t.Fatalf("incorrect projection scope: %+v %+v %s %s", client, protocol, jobID, projection)
				}
				return jobcontrol.NewArtifactProjectionResult([]jobcontrol.Artifact{{ID: "artifact-1", URL: "https://media.example/image.png", Bytes: []byte("image-bytes")}}, func() {
					releases++
					if recorder.Body.Len() == 0 {
						t.Fatal("projection released before writing response")
					}
				}), nil
			}}}
			handler.render(recorder, httptest.NewRequest(http.MethodGet, "/v1/images/jobs/job-1", nil), principal, current, test.delivery)
			var response struct {
				Created int64  `json:"created"`
				Model   string `json:"model"`
				Data    []struct {
					URL    string `json:"url"`
					Base64 string `json:"b64_json"`
				} `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusOK || response.Created != now.Unix() || response.Model != "gpt-image-2" || len(response.Data) != 1 || calls != 1 || releases != 1 {
				t.Fatalf("image response = %d %s, projections=%d releases=%d", recorder.Code, recorder.Body.String(), calls, releases)
			}
			item := response.Data[0]
			if test.projection == jobcontrol.ProjectionURL {
				if item.URL != "https://media.example/image.png" || item.Base64 != "" {
					t.Fatalf("URL projection = %+v", item)
				}
			} else if item.Base64 != base64.StdEncoding.EncodeToString([]byte("image-bytes")) || item.URL != "" {
				t.Fatalf("Base64 projection = %+v", item)
			}
		})
	}
}

func TestRenderFailureReleasesProjectionAndHidesArtifactDetails(t *testing.T) {
	t.Parallel()

	for _, projection := range []intake.Delivery{intake.DeliveryURL, intake.DeliveryBase64} {
		t.Run(string(projection), func(t *testing.T) {
			releases := 0
			handler := &Handler{controller: renderController{list: func(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
				return jobcontrol.NewArtifactProjectionResult([]jobcontrol.Artifact{{ID: "private-artifact-id"}}, func() { releases++ }), nil
			}}}
			current := jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job-1", Status: job.StatusSucceeded}}
			recorder := httptest.NewRecorder()
			handler.render(recorder, httptest.NewRequest(http.MethodGet, "/v1/images/jobs/job-1", nil), intake.AuthenticatedClient{}, current, projection)
			if recorder.Code != http.StatusServiceUnavailable || releases != 1 || strings.Contains(recorder.Body.String(), "private-artifact-id") {
				t.Fatalf("render failure = %d %s, releases=%d", recorder.Code, recorder.Body.String(), releases)
			}
		})
	}
}

type renderController struct {
	list func(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error)
}

func (controller renderController) ListArtifacts(ctx context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	return controller.list(ctx, client, protocol, jobID, projection)
}

func (renderController) GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return jobcontrol.Job{}, errors.New("unexpected GetJob")
}

func (renderController) CancelJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return jobcontrol.Job{}, errors.New("unexpected CancelJob")
}
