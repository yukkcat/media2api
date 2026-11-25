package jsonimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

type Config struct {
	Signing        *provider.SigningCredentials
	Now            func() time.Time
	Vendor         Vendor
	BaseURL        string
	APIKey         string
	Headers        http.Header
	HTTP           *httpx.Client
	InputResolver  provider.InputResolver
	MaxInputBytes  int64
	MaxOutputBytes int64
	Egress         *egress.Factory
}

type Executor struct {
	config              Config
	unknownImageFetcher interface {
		Open(context.Context, string) (artifactfetch.Result, error)
	}
}

func New(config Config) (*Executor, error) {
	if !config.Vendor.valid() {
		return nil, fmt.Errorf("unknown JSON image vendor")
	}
	if config.Vendor == Jimeng || config.Vendor == Hunyuan {
		if err := validateJimengSigning(config.Signing); err != nil {
			if config.Vendor == Hunyuan {
				return nil, fmt.Errorf("Hunyuan requires access_key_id (SecretId) and secret_access_key (SecretKey)")
			}
			return nil, err
		}
		signing := *config.Signing
		config.Signing = &signing
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.BaseURL == "" {
		switch config.Vendor {
		case Flux:
			config.BaseURL = "https://api.bfl.ai/v1"
		case Stability:
			config.BaseURL = "https://api.stability.ai/v2beta"
		case Hunyuan:
			config.BaseURL = "https://hunyuan.tencentcloudapi.com"
		case Zhipu:
			config.BaseURL = "https://open.bigmodel.cn/api/paas/v4"
		case Recraft:
			config.BaseURL = "https://external.api.recraft.ai/v1"
		case Firefly:
			config.BaseURL = "https://firefly-api.adobe.io"
		case MiniMax:
			config.BaseURL = "https://api.minimax.io/v1"
		case Jimeng:
			config.BaseURL = "https://visual.volcengineapi.com"
		case Qwen:
			return nil, fmt.Errorf("Qwen requires a workspace compatible-mode/v1 base URL")
		case Wan, QwenNative:
			return nil, fmt.Errorf("DashScope requires a regional /api/v1 base URL")
		case Imagen:
			return nil, fmt.Errorf("Imagen requires a Vertex AI project/location/publishers/google base URL")
		case Ideogram:
			config.BaseURL = "https://api.ideogram.ai/v1"
		case Seedream:
			config.BaseURL = "https://ark.cn-beijing.volces.com/api/v3"
		case Grok:
			config.BaseURL = "https://api.x.ai/v1"
		}
	}
	if _, err := httpx.JoinURL(config.BaseURL, "/images/generations"); err != nil {
		return nil, err
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = 192 << 20
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = 64 << 20
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("image byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{Timeout: 600 * time.Second, MaxRequestBytes: config.MaxInputBytes * 2, MaxResponseBytes: config.MaxOutputBytes * 2, Egress: config.Egress})
		if err != nil {
			return nil, err
		}
		config.HTTP = client
	}
	config.Headers = config.Headers.Clone()
	e := &Executor{config: config}
	if config.Vendor == Firefly {
		fetcher, err := artifactfetch.New(artifactfetch.FetchPolicy{MaxBytes: config.MaxOutputBytes, Egress: config.Egress})
		if err != nil {
			return nil, err
		}
		e.unknownImageFetcher = fetcher
	}
	return e, nil
}

func (e *Executor) PlanSubmission(s provider.CapabilitySnapshot) provider.CapabilityDecision {
	return e.config.Vendor.PlanSubmission(s)
}

func (e *Executor) Submit(ctx context.Context, s provider.ExecutionSnapshot) provider.Submission {
	ctx = channelpolicy.WithPolicy(ctx, s.ProcessingPolicy)
	if e.config.Vendor == Flux || e.config.Vendor == Hunyuan {
		return e.submitImageTask(ctx, s)
	}
	if e.config.Vendor == Jimeng {
		return e.submitJimeng(ctx, s)
	}
	if e.dashScopeAsync() {
		return e.submitDashScope(ctx, s)
	}
	if err := s.Validate(); err != nil {
		return notSent("invalid_snapshot")
	}
	if !e.PlanSubmission(s.Capability()).IsLossless() {
		return notSent("unsupported_image_conversion")
	}
	p, err := e.config.Vendor.project(s.Capability())
	if err != nil {
		return notSent("image_conversion_failed")
	}
	if e.config.Vendor == Zhipu && strings.EqualFold(e.config.Headers.Get(ZhipuAsyncHeader), "enable") {
		p.path = ZhipuAsyncPath
	}
	images, err := e.readInputs(ctx, s, p.inputs)
	if err != nil {
		return notSent("image_input_unavailable")
	}
	if e.config.Vendor == Firefly {
		images, err = e.uploadFireflyImages(ctx, images)
		if err != nil {
			return notSent("firefly_input_upload_failed")
		}
	}
	e.config.Vendor.bindImages(&p, images)
	p.body, err = provider.ApplyRequestBody(s, e.config.Vendor.Protocol(), p.body)
	if err != nil {
		return notSent("request_rules_failed")
	}
	body, contentType, err := e.config.Vendor.encodeWireBody(p.body)
	if err != nil {
		return notSent("image_encoding_failed")
	}
	endpoint, err := httpx.JoinURL(e.config.BaseURL, p.path)
	if err != nil {
		return notSent("invalid_endpoint")
	}
	headers := e.config.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if e.config.Vendor == Ideogram {
		if headers.Get("Api-Key") == "" {
			headers.Set("Api-Key", e.config.APIKey)
		}
	} else if headers.Get("Authorization") == "" && e.config.APIKey != "" {
		headers.Set("Authorization", "Bearer "+e.config.APIKey)
	}
	if e.config.Vendor == Firefly {
		headers.Set("x-model-version", "image5")
	}
	headers.Set("Content-Type", contentType)
	headers.Set("Accept", "application/json")
	headers.Del(ZhipuAsyncHeader)
	if e.config.Vendor.DashScope() {
		headers.Del("X-DashScope-Async")
		headers.Del("X-DashScope-SSE")
	}
	s.ProcessingPolicy.Request.ApplyHeaders(headers)
	x, err := e.config.HTTP.Do(ctx, httpx.Request{Method: http.MethodPost, URL: endpoint, Header: headers, Body: bytes.NewReader(body), ContentLength: int64(len(body))})
	if err != nil {
		return notSent("invalid_http_request")
	}
	if x.Err != nil {
		if x.Stage == provider.ExchangeBeforeRequestWrite {
			result := notSent("transport_before_write")
			result.Failure.Class = provider.FailureTransport
			return result
		}
		return ambiguous("image_exchange_incomplete", x)
	}
	if !x.SuccessfulStatus() {
		if e.config.Vendor == Stability {
			if failure := stabilityContentModerationFailure(x); failure != nil {
				return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
			}
		}
		failure := x.HTTPFailure("submit")
		if failure.Retry == provider.RetryReconcile {
			return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
		}
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	if e.config.Vendor == MiniMax {
		if failure := miniMaxRejection(x); failure != nil {
			return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
		}
	}
	if e.config.Vendor == Zhipu && p.path == ZhipuAsyncPath || e.config.Vendor == Stability && StabilityAsync(strings.TrimPrefix(p.path, "/stable-image/")) {
		return e.acceptCurrentTask(x)
	}
	if e.config.Vendor == Firefly {
		return e.acceptFirefly(x)
	}
	if x.StatusCode == http.StatusAccepted {
		return ambiguous("accepted_without_task", x)
	}
	completion, err := e.decode(x, p, s)
	if err != nil {
		return ambiguous("invalid_image_response", x)
	}
	return provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}
}

func (e *Executor) readInputs(ctx context.Context, s provider.ExecutionSnapshot, refs []media.ArtifactReference) ([]string, error) {
	projected := media.Request{Inputs: refs}
	projected.RestoreInputMetadata(s.Request)
	images := make([]string, 0, len(refs))
	remaining := e.config.MaxInputBytes
	for _, ref := range projected.Inputs {
		supportsURL, supportsBytes := e.config.Vendor.referenceTransports()
		format, err := provider.ReferenceFormat(s.ProcessingPolicy.Media, ref, supportsURL, supportsBytes)
		if err != nil {
			return nil, err
		}
		if format == "URL" {
			value, err := provider.ResolveInputURL(ctx, e.config.InputResolver, s, ref)
			if err != nil {
				return nil, err
			}
			images = append(images, value)
			continue
		}
		if e.config.InputResolver == nil {
			return nil, fmt.Errorf("image resolver unavailable")
		}
		input, err := e.config.InputResolver.Open(ctx, s, ref)
		if err != nil {
			return nil, err
		}
		if input.Reader == nil {
			return nil, fmt.Errorf("image reader unavailable")
		}
		data, readErr := io.ReadAll(io.LimitReader(input.Reader, remaining+1))
		closeErr := input.Reader.Close()
		if readErr != nil || closeErr != nil || int64(len(data)) > remaining || len(data) == 0 {
			return nil, fmt.Errorf("image input unreadable or exceeds byte limit")
		}
		remaining -= int64(len(data))
		mime := input.MediaType
		if mime == "" {
			mime = ref.MediaType
		}
		if !strings.HasPrefix(mime, "image/") || strings.ContainsAny(mime, ";,\r\n") {
			return nil, fmt.Errorf("invalid input image media type")
		}
		images = append(images, "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data))
	}
	return images, nil
}

func (v Vendor) referenceTransports() (supportsURL, supportsBytes bool) {
	switch v {
	case Jimeng:
		return true, false
	case Grok, Seedream, Flux, MiniMax, Wan, QwenNative, Qwen, Recraft, Hunyuan:
		return true, true
	default:
		// Multipart endpoints and Firefly's separate upload require bytes.
		return false, true
	}
}

func (e *Executor) decode(x httpx.Exchange, p projection, snapshot provider.ExecutionSnapshot) (_ *provider.Completion, err error) {
	if e.config.Vendor == Firefly {
		x.Body, err = normalizeFireflyResponse(x.Body)
		if err != nil {
			return nil, err
		}
	}
	if e.config.Vendor == Jimeng {
		x.Body, err = normalizeJimengResponse(x.Body)
		if err != nil {
			return nil, err
		}
	}
	if e.config.Vendor.structured() {
		x.Body, err = e.config.Vendor.normalizeResponse(x.Body)
		if err != nil {
			return nil, err
		}
	}
	if e.config.Vendor.imageAPI() {
		x.Body, err = e.config.Vendor.normalizeImageAPIResponse(x.Body)
		if err != nil {
			return nil, err
		}
	}
	var response struct {
		Data []struct {
			URL           string          `json:"url"`
			Base64        string          `json:"b64_json"`
			MIME          string          `json:"mime_type"`
			Format        string          `json:"output_format"`
			RevisedPrompt string          `json:"revised_prompt"`
			Error         json.RawMessage `json:"error"`
		} `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err = json.Unmarshal(x.Body, &response); err != nil {
		return nil, err
	}
	if hasError(response.Error) || len(response.Data) == 0 {
		return nil, fmt.Errorf("response has no final images")
	}
	warnings := append([]string(nil), p.warnings...)
	if e.config.Vendor == Stability {
		var envelope struct {
			FinishReason string `json:"finish_reason"`
		}
		if json.Unmarshal(x.Body, &envelope) == nil && envelope.FinishReason == "CONTENT_FILTERED" {
			warnings = append(warnings, stabilityContentFilteredWarning)
		}
	}
	completion := &provider.Completion{ProviderRequestID: x.RequestID, Warnings: warnings, ImageTarget: p.target}
	defer func() {
		if err != nil {
			for _, output := range completion.Outputs {
				if output.Inline != nil {
					_ = output.Inline.Close()
				}
			}
		}
	}()
	remaining := e.config.MaxOutputBytes
	for _, item := range response.Data {
		if hasError(item.Error) {
			return nil, fmt.Errorf("image response contains a failed output")
		}
		var output provider.OutputSource
		if item.Base64 == "" || (item.URL != "" && snapshot.DirectImageURL) {
			link, linkErr := e.urlOutput(item.URL, item.MIME, item.Format, p)
			if item.Base64 == "" && linkErr != nil {
				return nil, linkErr
			}
			if linkErr == nil && (item.Base64 == "" || snapshot.CanReturnImageURL(link.MediaType)) {
				output = link
			}
		}
		if output.Kind != provider.OutputSourceRemoteURL {
			data, decodeErr := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(item.Base64)), remaining+1))
			if decodeErr != nil || len(data) == 0 || int64(len(data)) > remaining {
				return nil, fmt.Errorf("invalid or oversized base64 image")
			}
			remaining -= int64(len(data))
			output.MediaType = http.DetectContentType(data)
			if !strings.HasPrefix(output.MediaType, "image/") {
				return nil, fmt.Errorf("decoded output is not an image")
			}
			output.Kind, output.Inline = provider.OutputSourceInline, io.NopCloser(bytes.NewReader(data))
		}
		completion.Outputs = append(completion.Outputs, output)
		if completion.RevisedPrompt == "" {
			completion.RevisedPrompt = provider.RedactResponseText(item.RevisedPrompt)
		}
	}
	completion.ImageExtensions, err = e.config.Vendor.decodeResultMetadata(x.Body)
	if err != nil {
		return nil, err
	}
	completion.UsageMeasurements = []media.UsageMeasurement{{Unit: "image", Quantity: int64(len(completion.Outputs))}}
	if err = completion.Validate(); err != nil {
		return nil, err
	}
	return completion, nil
}

func hasError(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

func (e *Executor) urlOutput(link, mime, format string, p projection) (provider.OutputSource, error) {
	if !media.ValidDirectImageURL(link) {
		return provider.OutputSource{}, fmt.Errorf("invalid image URL")
	}
	if mime == "" {
		if format == "" && (e.config.Vendor.imageAPI() || e.config.Vendor.creative()) {
			u, _ := url.Parse(link)
			switch suffix := strings.ToLower(strings.TrimPrefix(path.Ext(u.Path), ".")); suffix {
			case "png", "jpeg", "jpg", "webp":
				format = suffix
			}
		}
		if format == "" {
			format = optionString(p.body["output_format"])
		}
		switch format {
		case "png":
			mime = "image/png"
		case "jpeg", "jpg":
			mime = "image/jpeg"
		case "webp":
			mime = "image/webp"
		default:
			switch e.config.Vendor {
			case Firefly:
				mime = "image/unknown"
			case Qwen:
				mime = "image/png"
			default:
				mime = "image/jpeg"
			}
		}
	}
	if !strings.HasPrefix(mime, "image/") {
		return provider.OutputSource{}, fmt.Errorf("invalid output media type")
	}
	return provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: mime, URL: link}, nil
}

func notSent(code string) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{Class: provider.FailureInvalidRequest, Code: code, Message: "Image request could not be sent", Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
}

func ambiguous(code string, x httpx.Exchange) provider.Submission {
	stage := x.Stage
	if stage == "" || stage == provider.ExchangeBeforeRequestWrite {
		stage = provider.ExchangeRequestWriteStarted
	}
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: x.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: code, Message: "Image provider outcome requires reconciliation", Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: stage, ExchangeID: x.RequestID})}
}

func (e *Executor) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if e.config.Vendor == Zhipu || e.config.Vendor == Stability || e.config.Vendor == Firefly {
		return e.pollCurrentTask(ctx, operation)
	}
	if e.config.Vendor == Flux || e.config.Vendor == Hunyuan {
		return e.pollImageTask(ctx, operation)
	}
	if e.config.Vendor.DashScope() {
		return e.pollDashScope(ctx, operation)
	}
	if e.config.Vendor == Jimeng {
		return e.pollJimeng(ctx, operation)
	}
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: ambiguous("synchronous_images_have_no_poll", httpx.Exchange{}).Failure}
}

func (e *Executor) Cancel(context.Context, provider.OperationContext) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationNotSupported}
}

func (e *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if e.config.Vendor == Zhipu || e.config.Vendor == Stability || e.config.Vendor == Firefly {
		if request.Validate() == nil && request.Remote != nil {
			return provider.ReconciliationFromPoll(*request.Remote, e.pollCurrentTask(ctx, provider.OperationContext{Execution: request.Execution, Remote: *request.Remote}))
		}
		return provider.NewReviewRequired("image_task_id_required", "A saved task ID is required; uncertain image submissions must not be repeated")
	}
	if e.config.Vendor == Flux || e.config.Vendor == Hunyuan {
		if request.Validate() == nil && request.Remote != nil {
			return provider.ReconciliationFromPoll(*request.Remote, e.pollImageTask(ctx, provider.OperationContext{Execution: request.Execution, Remote: *request.Remote}))
		}
		return provider.NewReviewRequired("image_task_id_required", "A saved task reference is required to recover an uncertain image submission")
	}
	if e.config.Vendor.DashScope() {
		if request.Validate() == nil && request.Remote != nil {
			return provider.ReconciliationFromPoll(*request.Remote, e.pollDashScope(ctx, provider.OperationContext{Execution: request.Execution, Remote: *request.Remote}))
		}
		return provider.NewReviewRequired("dashscope_task_id_required", "DashScope requires a known task_id to recover an uncertain submission")
	}
	if e.config.Vendor == Jimeng {
		if request.Validate() == nil && request.Remote != nil {
			return provider.ReconciliationFromPoll(*request.Remote, e.pollJimeng(ctx, provider.OperationContext{Execution: request.Execution, Remote: *request.Remote}))
		}
		return provider.NewReviewRequired("jimeng_task_id_required", "Jimeng requires a known task_id to recover an uncertain submission")
	}
	return provider.NewReviewRequired("synchronous_images_require_review", "This synchronous image API has no lookup for an uncertain submission")
}

var _ provider.Executor = (*Executor)(nil)
var _ provider.EvidenceReconciler = (*Executor)(nil)
