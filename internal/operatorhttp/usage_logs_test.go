package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type usageLogReaderStub struct {
	page        controlplane.Page[controlplane.UsageLog]
	seen        controlplane.UsageLogPageRequest
	detail      controlplane.UsageLogDetail
	detailSeen  controlplane.UsageLogDetailRequest
	hideSeen    controlplane.UsageLogHideRequest
	hideCount   int
	deleteSeen  controlplane.UsageArtifactDeleteRequest
	deleteCount int
	deleteError error
}

func (stub *usageLogReaderStub) ListUsageLogs(_ context.Context, request controlplane.UsageLogPageRequest) (controlplane.Page[controlplane.UsageLog], error) {
	stub.seen = request
	return stub.page, nil
}

func (stub *usageLogReaderStub) GetUsageLog(_ context.Context, request controlplane.UsageLogDetailRequest) (controlplane.UsageLogDetail, error) {
	stub.detailSeen = request
	if stub.detail.ID != "" {
		return stub.detail, nil
	}
	return controlplane.UsageLogDetail{}, controlplane.ErrUsageLogNotFound
}

func (stub *usageLogReaderStub) HideUsageLogs(_ context.Context, request controlplane.UsageLogHideRequest) (int, error) {
	stub.hideSeen = request
	return stub.hideCount, nil
}

func (stub *usageLogReaderStub) DeleteUsageArtifacts(_ context.Context, request controlplane.UsageArtifactDeleteRequest) (int, error) {
	stub.deleteSeen = request
	return stub.deleteCount, stub.deleteError
}

func TestListUsageLogsReturnsOneRowPerJob(t *testing.T) {
	clientStatus, upstreamStatus := http.StatusOK, http.StatusBadGateway
	deliveredOutputs := 2
	inputTokens, outputTokens := "1234", "56"
	reader := &usageLogReaderStub{page: controlplane.Page[controlplane.UsageLog]{Data: []controlplane.UsageLog{{
		ID: "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", TenantID: testOperatorTenant,
		ClientKeyID: "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", ClientKeyPrefix: "m2a_live_",
		PublicModelID: "image-pro", RequestID: "req_01ARZ3NDEKTSV4RRFFQ69G5FAW",
		ClientProtocol: "OPENAI", MediaKind: "image", Operation: "edit", IsStream: true, Status: "SUCCEEDED", CreatedAt: time.Unix(1, 0).UTC(),
		UpdatedAt: time.Unix(2, 0).UTC(), ExpectedOutputs: 2, ArtifactCount: 2, DeliveredOutputs: &deliveredOutputs,
		ClientStatusCode: &clientStatus, UpstreamStatusCode: &upstreamStatus,
		InputTokens: &inputTokens, OutputTokens: &outputTokens, ResponseFormat: "URL", DeliveryMode: "LOCAL_URL",
	}}}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	params := url.Values{"limit": {"7"}, "after": {"job_01ARZ3NDEKTSV4RRFFQ69G5FAZ"}, "status": {"FAILED"}, "delivery_mode": {"LOCAL_URL"}, "time_field": {"terminal_at"}, "search": {"older request"}, "model": {"model-x"}, "channel_id": {"chn_01ARZ3NDEKTSV4RRFFQ69G5FAZ"}, "client_key_id": {"ck_01ARZ3NDEKTSV4RRFFQ69G5FB1"}, "from": {"2026-09-01T00:00:00Z"}, "to": {"2026-10-01T00:00:00Z"}, "include_artifacts": {"true"}, "include_hidden": {"true"}, "managed_images_only": {"true"}}
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/jobs?"+params.Encode(), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Data[0]["id"] != "job_01ARZ3NDEKTSV4RRFFQ69G5FAV" || body.Data[0]["artifact_count"] != float64(2) ||
		body.Data[0]["delivered_outputs"] != float64(2) || body.Data[0]["delivery_mode"] != "LOCAL_URL" ||
		body.Data[0]["client_status_code"] != float64(http.StatusOK) || body.Data[0]["upstream_status_code"] != float64(http.StatusBadGateway) ||
		body.Data[0]["input_tokens"] != inputTokens || body.Data[0]["output_tokens"] != outputTokens || body.Data[0]["response_format"] != "URL" || body.Data[0]["is_stream"] != true {
		t.Fatalf("body = %s", response.Body.String())
	}
	if reader.seen.TenantID != testOperatorTenant || reader.seen.Limit != 7 || reader.seen.After == "" {
		t.Fatalf("request = %+v", reader.seen)
	}
	if reader.seen.Search != "older request" || reader.seen.Status != "FAILED" || reader.seen.DeliveryMode != "LOCAL_URL" || reader.seen.TimeField != "terminal_at" || reader.seen.Model != "model-x" || reader.seen.ChannelID == "" || reader.seen.ClientKeyID == "" || reader.seen.From == nil || reader.seen.To == nil {
		t.Fatalf("lost filters=%+v", reader.seen)
	}
	if !reader.seen.IncludeArtifacts {
		t.Fatalf("include_artifacts was not forwarded: %+v", reader.seen)
	}
	if !reader.seen.ManagedImagesOnly {
		t.Fatalf("managed_images_only was not forwarded: %+v", reader.seen)
	}
	if !reader.seen.IncludeHidden {
		t.Fatalf("include_hidden was not forwarded: %+v", reader.seen)
	}
}

func TestHideUsageLogsIsTenantScopedAndIdempotent(t *testing.T) {
	reader := &usageLogReaderStub{hideCount: 2}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	body := strings.NewReader(`{"job_ids":["job_01ARZ3NDEKTSV4RRFFQ69G5FAV","job_01ARZ3NDEKTSV4RRFFQ69G5FAW"]}`)
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/jobs/hide", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if reader.hideSeen.TenantID != testOperatorTenant || len(reader.hideSeen.JobIDs) != 2 || response.Body.String() != `{"hidden":2}`+"\n" {
		t.Fatalf("hide request=%+v body=%s", reader.hideSeen, response.Body.String())
	}
}

func TestHideUsageLogsRejectsMissingIDs(t *testing.T) {
	reader := &usageLogReaderStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/jobs/hide", strings.NewReader(`{"job_ids":[]}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if reader.hideSeen.TenantID != "" {
		t.Fatalf("hider called for invalid request: %+v", reader.hideSeen)
	}
}

func TestDeleteUsageArtifactsSendsExactScopedPairs(t *testing.T) {
	reader := &usageLogReaderStub{deleteCount: 2}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	body := strings.NewReader(`{"artifacts":[{"job_id":"job_01ARZ3NDEKTSV4RRFFQ69G5FAV","artifact_id":"art_01ARZ3NDEKTSV4RRFFQ69G5FAW"},{"job_id":"job_01ARZ3NDEKTSV4RRFFQ69G5FAZ","artifact_id":"art_01ARZ3NDEKTSV4RRFFQ69G5FB1"}]}`)
	response := performAuthorized(handler, http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/artifacts/delete", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if reader.deleteSeen.TenantID != testOperatorTenant || len(reader.deleteSeen.Artifacts) != 2 ||
		reader.deleteSeen.Artifacts[0] != (controlplane.UsageArtifactIdentity{JobID: "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAW"}) || response.Body.String() != `{"removed":2}`+"\n" {
		t.Fatalf("delete request=%+v body=%s", reader.deleteSeen, response.Body.String())
	}
}

func TestDeleteUsageArtifactsRejectsMissingOrStaleSelections(t *testing.T) {
	reader := &usageLogReaderStub{deleteError: controlplane.ErrUsageArtifactConflict}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/artifacts/delete"
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(`{"artifacts":[]}`))
	if response.Code != http.StatusBadRequest || len(reader.deleteSeen.Artifacts) != 0 {
		t.Fatalf("empty selection status=%d request=%+v", response.Code, reader.deleteSeen)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(`{"artifacts":[{"job_id":"job_01ARZ3NDEKTSV4RRFFQ69G5FAV","artifact_id":"art_01ARZ3NDEKTSV4RRFFQ69G5FAW"}]}`))
	if response.Code != http.StatusConflict {
		t.Fatalf("stale selection status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestUsageDetailIsSeparateScopedEndpoint(t *testing.T) {
	reader := &usageLogReaderStub{detail: controlplane.UsageLogDetail{UsageLog: controlplane.UsageLog{ID: "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", TenantID: testOperatorTenant, MediaKind: "image", Operation: "edit", CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(2, 0).UTC()}, Prompt: "real persisted prompt", Attempts: []controlplane.UsageAttempt{{ID: "att_01ARZ3NDEKTSV4RRFFQ69G5FAZ", Sequence: 1, ErrorCode: "provider_error", ErrorMessage: "rejected", UpstreamStatus: 429, FailureClass: "rate_limited", RetryScope: "new_attempt_any_route", ProviderLiability: "none", CreatedAt: time.Unix(1, 0).UTC()}}, Artifacts: []controlplane.UsageArtifact{}, Exchanges: []controlplane.UsageHTTPExchange{{RequestID: "req_01ARZ3NDEKTSV4RRFFQ69G5FAZ", Method: "POST", Path: "/v1/images/generations", Status: http.StatusOK, ContentType: "application/json", Headers: map[string]string{"Content-Type": "application/json"}, Body: `{"created":1,"data":[]}`, BodyState: "complete", CreatedAt: time.Unix(1, 0).UTC()}}}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/jobs/"+reader.detail.ID, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	attempt := body["attempts"].([]any)[0].(map[string]any)
	exchange := body["exchanges"].([]any)[0].(map[string]any)
	if body["prompt"] != "real persisted prompt" || body["job"].(map[string]any)["operation"] != "edit" || len(body["attempts"].([]any)) != 1 || reader.detailSeen.TenantID != testOperatorTenant || attempt["upstream_status"] != float64(429) || attempt["failure_class"] != "rate_limited" || attempt["retry_scope"] != "new_attempt_any_route" || attempt["provider_liability"] != "none" || exchange["request_id"] != "req_01ARZ3NDEKTSV4RRFFQ69G5FAZ" || exchange["body"] != `{"created":1,"data":[]}` || exchange["body_state"] != "complete" || exchange["request_body_state"] != "not_recorded" || exchange["request_headers"].(map[string]any) == nil {
		t.Fatalf("body=%s seen=%+v", response.Body.String(), reader.detailSeen)
	}
	reader.detail = controlplane.UsageLogDetail{}
	response = performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/jobs/job_01ARZ3NDEKTSV4RRFFQ69G5FAV", nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing detail=%d", response.Code)
	}
}

func TestUsageDetailContractDocumentsAreOptional(t *testing.T) {
	reader := &usageLogReaderStub{detail: controlplane.UsageLogDetail{UsageLog: controlplane.UsageLog{ID: "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", TenantID: testOperatorTenant, CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(2, 0).UTC()}, ImageRequest: &controlplane.UsageContractDocument{Body: `{"kind":"image"}`, Truncated: false}, ImageResult: &controlplane.UsageContractDocument{Body: `{"outcome":"complete"}`, Truncated: true}}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/jobs/" + reader.detail.ID
	response := performAuthorized(handler, http.MethodGet, path, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var request, result controlplane.UsageContractDocument
	if json.Unmarshal(body["image_request"], &request) != nil || json.Unmarshal(body["image_result"], &result) != nil || request != *reader.detail.ImageRequest || result != *reader.detail.ImageResult {
		t.Fatalf("lost persisted projections: %s", response.Body.String())
	}
	reader.detail.ImageRequest, reader.detail.ImageResult = nil, nil
	response = performAuthorized(handler, http.MethodGet, path, nil)
	if strings.Contains(response.Body.String(), "image_request") || strings.Contains(response.Body.String(), "image_result") {
		t.Fatalf("missing contracts should be omitted: %s", response.Body.String())
	}
}

func TestUsageExpirySharedByListAndDetail(t *testing.T) {
	created := time.Unix(1, 0).UTC()
	expiry := created.Add(time.Hour)
	item := controlplane.UsageArtifact{
		ID: "art_01ARZ3NDEKTSV4RRFFQ69G5FAZ", ContentStatus: "AVAILABLE", RetentionStatus: "RETAINED",
		MediaType: "image/png", StorageLocation: "OBJECT", CreatedAt: created, ExpiresAt: &expiry,
	}
	job := controlplane.UsageLog{ID: "job_01ARZ3NDEKTSV4RRFFQ69G5FAV", TenantID: testOperatorTenant,
		CreatedAt: created, UpdatedAt: created, Status: "SUCCEEDED", Artifacts: []controlplane.UsageArtifact{item}}
	reader := &usageLogReaderStub{page: controlplane.Page[controlplane.UsageLog]{Data: []controlplane.UsageLog{job}},
		detail: controlplane.UsageLogDetail{UsageLog: job, Artifacts: job.Artifacts}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageLogs: reader})
	base := "/operator/v1/tenants/" + testOperatorTenant + "/jobs"
	var list struct {
		Data []struct {
			Status    string           `json:"status"`
			Artifacts []map[string]any `json:"artifacts"`
		} `json:"data"`
	}
	response := performAuthorized(handler, http.MethodGet, base+"?include_artifacts=true", nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list.Data) != 1 || len(list.Data[0].Artifacts) != 1 {
		t.Fatalf("artifact list=%d %s", response.Code, response.Body.String())
	}
	var detail struct {
		Artifacts []map[string]any `json:"artifacts"`
	}
	response = performAuthorized(handler, http.MethodGet, base+"/"+job.ID, nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil || len(detail.Artifacts) != 1 {
		t.Fatalf("artifact detail=%d %s", response.Code, response.Body.String())
	}
	for _, artifact := range []map[string]any{list.Data[0].Artifacts[0], detail.Artifacts[0]} {
		if artifact["expires_at"] != expiry.Format(time.RFC3339) || artifact["storage_location"] != "OBJECT" {
			t.Fatalf("artifact expiry lost: %+v", artifact)
		}
	}
}
