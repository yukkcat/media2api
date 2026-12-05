// Package openai implements the OpenAI Images HTTP protocol for provider
// Channels. The adapter is intentionally an Executor: it performs no retry,
// scheduling or object-store work.
package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

const (
	defaultBaseURL      = "https://api.openai.com/v1"
	defaultPollPath     = "/images/tasks/{id}"
	defaultMaxOutput    = 64 << 20
	defaultMaxInput     = 192 << 20
	defaultImageMIME    = "image/png"
	defaultPollMethod   = http.MethodGet
	defaultCancelMethod = http.MethodPost
)

var (
	ErrInputResolverUnavailable = errors.New("OpenAI image input resolver is unavailable")
	ErrUnsupportedOperation     = errors.New("OpenAI Images operation is unsupported")
)

// Input and InputResolver are kept as aliases for package-level compatibility;
// the shared provider seam lets every provider protocol use one resolver.
type Input = provider.Input
type InputResolver = provider.InputResolver

type Config struct {
	BaseURL          string
	APIKey           string
	Headers          http.Header
	HTTP             *httpx.Client
	InputResolver    InputResolver
	ProgressSink     provider.ProgressSink
	MaxInputBytes    int64
	MaxOutputBytes   int64
	PollPathTemplate string
	PollMethod       string
	CancelPath       string
	CancelMethod     string
}

type Executor struct {
	protocol         string
	baseURL          string
	apiKey           string
	headers          http.Header
	http             *httpx.Client
	inputResolver    InputResolver
	progress         provider.ProgressSink
	maxInputBytes    int64
	maxOutputBytes   int64
	pollPathTemplate string
	pollMethod       string
	cancelPath       string
	cancelMethod     string
}

func New(config Config) (*Executor, error) {
	return newExecutor(config, "OPENAI")
}

// NewMedia2API shares the Images HTTP lifecycle while keeping its own frozen
// route identity and extended request semantics. It never defaults to OpenAI.
func NewMedia2API(config Config) (*Executor, error) {
	if strings.TrimSpace(config.BaseURL) == "" {
		return nil, errors.New("Media2API base URL is required")
	}
	if strings.TrimSpace(config.PollPathTemplate) == "" {
		config.PollPathTemplate = "/images/jobs/{id}"
	}
	if strings.TrimSpace(config.CancelPath) == "" {
		config.CancelPath = "/images/jobs/{id}/cancel"
	}
	return newExecutor(config, "MEDIA2API")
}

func newExecutor(config Config, protocol string) (*Executor, error) {
	if strings.TrimSpace(config.BaseURL) == "" {
		config.BaseURL = defaultBaseURL
	}
	if _, err := httpx.JoinURL(config.BaseURL, "/health"); err != nil {
		return nil, fmt.Errorf("OpenAI base URL: %w", err)
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = defaultMaxInput
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = defaultMaxOutput
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("OpenAI image byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{
			MaxRequestBytes:  config.MaxInputBytes,
			MaxResponseBytes: config.MaxOutputBytes,
			UserAgent:        "media2api/openai",
		})
		if err != nil {
			return nil, err
		}
		config.HTTP = client
	}
	if strings.TrimSpace(config.PollPathTemplate) == "" {
		config.PollPathTemplate = defaultPollPath
	}
	if strings.TrimSpace(config.PollMethod) == "" {
		config.PollMethod = defaultPollMethod
	}
	if !validMethod(config.PollMethod) {
		return nil, fmt.Errorf("OpenAI poll method is invalid")
	}
	if strings.TrimSpace(config.CancelMethod) == "" {
		config.CancelMethod = defaultCancelMethod
	}
	if !validMethod(config.CancelMethod) {
		return nil, fmt.Errorf("OpenAI cancel method is invalid")
	}
	return &Executor{
		protocol:         protocol,
		baseURL:          strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"),
		apiKey:           strings.TrimSpace(config.APIKey),
		headers:          cloneHeader(config.Headers),
		http:             config.HTTP,
		inputResolver:    config.InputResolver,
		progress:         config.ProgressSink,
		maxInputBytes:    config.MaxInputBytes,
		maxOutputBytes:   config.MaxOutputBytes,
		pollPathTemplate: strings.TrimSpace(config.PollPathTemplate),
		pollMethod:       strings.ToUpper(strings.TrimSpace(config.PollMethod)),
		cancelPath:       strings.TrimSpace(config.CancelPath),
		cancelMethod:     strings.ToUpper(strings.TrimSpace(config.CancelMethod)),
	}, nil
}

func (executor *Executor) Submit(ctx context.Context, snapshot provider.ExecutionSnapshot) provider.Submission {
	if err := snapshot.Validate(); err != nil {
		return notSent(provider.FailureInvalidRequest, "invalid_snapshot", err)
	}
	decision := executor.PlanSubmission(snapshot.Capability())
	if err := decision.Validate(); err != nil {
		return notSent(provider.FailureInternal, "invalid_capability_decision", err)
	}
	if !decision.IsLossless() {
		return capabilityNotSent(*decision.Issue)
	}
	if err := executor.validateIdentity(snapshot.Capability()); err != nil {
		return notSent(provider.FailureInvalidRequest, "protocol_mismatch", err)
	}
	if snapshot.Request.ImageContract != nil {
		projected, err := snapshot.Request.ProjectImageProtocol(executor.protocol, snapshot.UpstreamModelID)
		if err != nil {
			return notSent(provider.FailureInvalidRequest, "image_conversion_failed", err)
		}
		snapshot.Request = projected
	}
	if snapshot.Request.Kind != media.KindImage {
		return notSent(provider.FailureInvalidRequest, "image_kind_required", errors.New("OpenAI Images accepts image Jobs only"))
	}

	var request httpx.Request
	var err error
	switch snapshot.Request.Operation {
	case media.OperationGenerate:
		request, err = executor.generationRequest(snapshot)
	case media.OperationEdit:
		jsonEdit := executor.protocol == "MEDIA2API" || len(nativeOptions(snapshot.Request).Images) > 0
		for _, ref := range snapshot.Request.Inputs {
			format, formatErr := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, ref, true, true)
			if formatErr != nil {
				return notSent(provider.FailureInvalidRequest, "reference_format_invalid", formatErr)
			}
			jsonEdit = jsonEdit || format == "URL"
		}
		if snapshot.Request.Mask != nil {
			format, formatErr := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, *snapshot.Request.Mask, true, true)
			if formatErr != nil {
				return notSent(provider.FailureInvalidRequest, "reference_format_invalid", formatErr)
			}
			jsonEdit = jsonEdit || format == "URL"
		}
		if jsonEdit {
			request, err = executor.jsonEditRequest(ctx, snapshot)
		} else {
			request, err = executor.multipartRequest(ctx, snapshot, "/images/edits")
		}
	case media.OperationVariation:
		request, err = executor.multipartRequest(ctx, snapshot, "/images/variations")
	case media.OperationUpscale:
		return notSent(provider.FailureInvalidRequest, "unsupported_operation", ErrUnsupportedOperation)
	default:
		return notSent(provider.FailureInvalidRequest, "unsupported_operation", ErrUnsupportedOperation)
	}
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "request_build_failed", err)
	}
	snapshot.ProcessingPolicy.Request.ApplyHeaders(request.Header)
	executor.applyProtocolHeader(request.Header)
	var exchange httpx.Exchange
	var exchangeErr error
	if snapshot.Request.NativeRequest != nil && snapshot.Request.NativeRequest.Stream {
		request.Header.Set("Accept", "text/event-stream")
		exchange, exchangeErr = executor.http.DoStream(ctx, request, func(ctx context.Context, event provider.StreamEvent) error {
			// Partial previews are transient and never certify completion. The
			// final event is emitted by the client adapter only after Artifact
			// verification and durable Job completion succeed.
			var envelope struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(event.Data, &envelope); err != nil {
				return err
			}
			kind := firstNonEmpty(envelope.Type, event.Event)
			// On-demand synchronous images remain request-local. The completed
			// image is delivered through the volatile output channel; do not put
			// preview image bytes into the persistent progress stream.
			if snapshot.Request.SynchronousOutput && snapshot.ProcessingPolicy.Media.OutputSaveMode == "ON_DEMAND" {
				return nil
			}
			if executor.progress != nil && (kind == "image_generation.partial_image" || kind == "image_edit.partial_image") {
				data, err := provider.RedactResponseURLs(event.Data)
				if err != nil {
					return err
				}
				event.Data = data
				_ = executor.progress.Publish(ctx, snapshot, event)
			}
			return nil
		})
	} else {
		exchange, exchangeErr = executor.http.Do(ctx, request)
	}
	if exchangeErr != nil {
		return notSent(provider.FailureInternal, "http_request_invalid", exchangeErr)
	}
	if exchange.Err != nil {
		return executor.submitTransportOutcome(exchange)
	}
	return executor.submitResponseOutcome(exchange, snapshot)
}

func capabilityNotSent(issue provider.CapabilityIssue) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{
		Class: provider.FailureInvalidRequest, Code: issue.Code, Param: issue.Param, Message: issue.Message,
		Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	}}
}

func (executor *Executor) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if err := operation.Validate(); err != nil {
		return pollAmbiguous("invalid_operation", err, provider.ExchangeRequestWriteStarted)
	}
	if err := executor.validateIdentity(operation.Execution.Capability()); err != nil {
		return pollAmbiguous("protocol_mismatch", err, provider.ExchangeRequestWriteStarted)
	}
	path, err := executor.operationPath(executor.pollPathTemplate, operation.Remote.ID)
	if err != nil {
		return pollAmbiguous("invalid_poll_path", err, provider.ExchangeRequestWriteStarted)
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, path)
	if err != nil {
		return pollAmbiguous("invalid_poll_url", err, provider.ExchangeRequestWriteStarted)
	}
	exchange, exchangeErr := executor.http.Do(ctx, httpx.Request{
		Method: executor.pollMethod,
		URL:    endpoint,
		Header: executor.authHeaders(operation.Execution.ProviderIdempotencyKey),
	})
	if exchangeErr != nil {
		return pollAmbiguous("http_request_invalid", exchangeErr, provider.ExchangeRequestWriteStarted)
	}
	if exchange.Err != nil {
		return executor.pollTransportOutcome(exchange)
	}
	return executor.pollResponseOutcome(exchange, operation)
}

// Reconcile investigates only the Remote Operation already attached to the
// Attempt. OpenAI-compatible image endpoints do not expose a portable lookup
// by idempotency key, so missing remote evidence requires operator review.
func (executor *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := request.Validate(); err != nil {
		return provider.NewReviewRequired("invalid_reconciliation_request", err.Error())
	}
	if err := executor.validateIdentity(request.Execution.Capability()); err != nil {
		return provider.NewReviewRequired("protocol_mismatch", err.Error())
	}
	if request.Remote == nil {
		return provider.NewReviewRequired(
			"openai_reconciliation_lookup_unavailable",
			"OpenAI-compatible image protocol cannot prove submission state without a Remote Operation ID",
		)
	}
	remote := *request.Remote
	if remote.ProviderRequestID == "" {
		remote.ProviderRequestID = request.ProviderRequestID
	}
	poll := executor.Poll(ctx, provider.OperationContext{Execution: request.Execution, Remote: remote})
	return provider.ReconciliationFromPoll(remote, poll)
}

func (executor *Executor) Cancel(ctx context.Context, operation provider.OperationContext) provider.Cancellation {
	if err := operation.Validate(); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{
			Class: provider.FailureInvalidRequest, Code: "invalid_operation", Message: safeMessage(err),
			Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone,
			Stage: provider.ExchangeBeforeRequestWrite,
		}}
	}
	if err := executor.validateIdentity(operation.Execution.Capability()); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{
			Class: provider.FailureInvalidRequest, Code: "protocol_mismatch", Message: err.Error(),
			Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
		}}
	}
	if executor.cancelPath == "" {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	path, err := executor.operationPath(executor.cancelPath, operation.Remote.ID)
	if err != nil {
		return cancellationAmbiguous("invalid_cancel_path", err)
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, path)
	if err != nil {
		return cancellationAmbiguous("invalid_cancel_url", err)
	}
	exchange, exchangeErr := executor.http.Do(ctx, httpx.Request{
		Method: executor.cancelMethod,
		URL:    endpoint,
		Header: executor.authHeaders(operation.Execution.ProviderIdempotencyKey),
	})
	if exchangeErr != nil {
		return cancellationAmbiguous("http_request_invalid", exchangeErr)
	}
	if exchange.Err != nil {
		if exchange.Stage == provider.ExchangeBeforeRequestWrite {
			return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{
				Class: provider.FailureTransport, Code: "cancel_not_sent", Message: "provider cancellation was not sent",
				Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: exchange.Stage,
			}}
		}
		return cancellationAmbiguous("cancel_transport_failed", exchange.Err)
	}
	if exchange.SuccessfulStatus() {
		if executor.protocol == "MEDIA2API" {
			response, err := decodeImageResponse(exchange.Body)
			if err != nil {
				return cancellationAmbiguous("invalid_cancel_response", err)
			}
			switch strings.ToLower(strings.TrimSpace(response.Status)) {
			case "canceled", "cancelled":
				return provider.Cancellation{Disposition: provider.CancellationConfirmed}
			case "pending", "queued", "running", "processing":
				return provider.Cancellation{Disposition: provider.CancellationRequested}
			case "completed", "succeeded", "success", "failed", "error":
				return provider.Cancellation{Disposition: provider.CancellationTooLate}
			}
			if len(response.Data) > 0 || response.Error != nil {
				return provider.Cancellation{Disposition: provider.CancellationTooLate}
			}
			return cancellationAmbiguous("unknown_cancel_status", errors.New("provider did not confirm cancellation"))
		}
		return provider.Cancellation{Disposition: provider.CancellationConfirmed}
	}
	if exchange.StatusCode == http.StatusNotFound {
		return provider.Cancellation{Disposition: provider.CancellationTooLate}
	}
	if exchange.StatusCode == http.StatusMethodNotAllowed || exchange.StatusCode == http.StatusNotImplemented {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	return cancellationAmbiguous("cancel_rejected", errors.New("provider did not confirm cancellation"))
}

func (executor *Executor) generationRequest(snapshot provider.ExecutionSnapshot) (httpx.Request, error) {
	if len(snapshot.Request.Inputs) != 0 || snapshot.Request.Mask != nil {
		return httpx.Request{}, fmt.Errorf("generation cannot include image inputs")
	}
	body := map[string]any{
		"model":  snapshot.UpstreamModelID,
		"prompt": snapshot.Request.Prompt,
	}
	addImageCount(body, snapshot.Request)
	executor.addOptions(body, snapshot.Request)
	addNativeOptions(body, snapshot.Request)
	body, err := provider.ApplyRequestBody(snapshot, executor.protocol, body)
	if err != nil {
		return httpx.Request{}, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return httpx.Request{}, fmt.Errorf("encode OpenAI generation request: %w", err)
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, "/images/generations")
	if err != nil {
		return httpx.Request{}, err
	}
	return httpx.Request{
		Method:        http.MethodPost,
		URL:           endpoint,
		Header:        withContentType(executor.authHeaders(snapshot.ProviderIdempotencyKey), "application/json"),
		Body:          bytes.NewReader(encoded),
		ContentLength: int64(len(encoded)),
	}, nil
}

func (executor *Executor) multipartRequest(ctx context.Context, snapshot provider.ExecutionSnapshot, path string) (httpx.Request, error) {
	if len(snapshot.Request.Inputs) == 0 {
		return httpx.Request{}, fmt.Errorf("%s requires at least one image input", snapshot.Request.Operation)
	}
	if executor.inputResolver == nil {
		return httpx.Request{}, ErrInputResolverUnavailable
	}
	for _, ref := range snapshot.Request.Inputs {
		if _, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, ref, false, true); err != nil {
			return httpx.Request{}, err
		}
	}
	if snapshot.Request.Mask != nil {
		if _, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, *snapshot.Request.Mask, false, true); err != nil {
			return httpx.Request{}, err
		}
	}
	body := newBoundedBody(executor.maxInputBytes)
	writer := multipart.NewWriter(body)
	fields := map[string]any{"model": snapshot.UpstreamModelID}
	addImageCount(fields, snapshot.Request)
	if snapshot.Request.Prompt != "" {
		fields["prompt"] = snapshot.Request.Prompt
	}
	executor.addOptions(fields, snapshot.Request)
	addNativeOptions(fields, snapshot.Request)
	fields, err := provider.ApplyRequestBody(snapshot, executor.protocol, fields)
	if err != nil {
		return httpx.Request{}, err
	}
	for name, value := range fields {
		text, ok := value.(string)
		if !ok {
			raw, encodeErr := json.Marshal(value)
			if encodeErr != nil {
				return httpx.Request{}, encodeErr
			}
			text = string(raw)
		}
		if err := writer.WriteField(name, text); err != nil {
			return httpx.Request{}, err
		}
	}
	imageField := "image"
	if _, known := documentedImageModel(snapshot.UpstreamModelID); known && len(snapshot.Request.Inputs) > 1 {
		// OpenAI's array form uses repeated image[] parts. Keep the historical
		// encoding for unknown relay models outside the documented profile set.
		imageField = "image[]"
	}
	for index, reference := range snapshot.Request.Inputs {
		input, err := executor.inputResolver.Open(ctx, snapshot, reference)
		if err != nil {
			return httpx.Request{}, fmt.Errorf("open image input %d: %w", index, err)
		}
		if input.Reader == nil {
			return httpx.Request{}, fmt.Errorf("image input %d has no reader", index)
		}
		func() {
			defer func() {
				if closeErr := input.Reader.Close(); err == nil && closeErr != nil {
					err = closeErr
				}
			}()
			filename := safeFilename(input.Filename, index, input.MediaType)
			part, partErr := writer.CreateFormFile(imageField, filename)
			if partErr != nil {
				err = partErr
				return
			}
			limited := io.LimitReader(input.Reader, executor.maxInputBytes+1)
			written, copyErr := io.Copy(part, limited)
			if copyErr != nil {
				err = copyErr
				return
			}
			if written > executor.maxInputBytes {
				err = httpx.ErrRequestTooLarge
			}
		}()
		if err != nil {
			return httpx.Request{}, fmt.Errorf("encode image input %d: %w", index, err)
		}
	}
	if snapshot.Request.Mask != nil {
		input, err := executor.inputResolver.Open(ctx, snapshot, *snapshot.Request.Mask)
		if err != nil {
			return httpx.Request{}, fmt.Errorf("open image mask: %w", err)
		}
		if input.Reader == nil {
			return httpx.Request{}, fmt.Errorf("image mask has no reader")
		}
		func() {
			defer func() {
				if closeErr := input.Reader.Close(); err == nil && closeErr != nil {
					err = closeErr
				}
			}()
			part, partErr := writer.CreateFormFile("mask", safeFilename(input.Filename, 0, input.MediaType))
			if partErr != nil {
				err = partErr
				return
			}
			written, copyErr := io.Copy(part, io.LimitReader(input.Reader, executor.maxInputBytes+1))
			if copyErr != nil {
				err = copyErr
				return
			}
			if written > executor.maxInputBytes {
				err = httpx.ErrRequestTooLarge
			}
		}()
		if err != nil {
			return httpx.Request{}, fmt.Errorf("encode image mask: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return httpx.Request{}, err
	}
	if int64(body.Len()) > executor.maxInputBytes {
		return httpx.Request{}, httpx.ErrRequestTooLarge
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, path)
	if err != nil {
		return httpx.Request{}, err
	}
	return httpx.Request{
		Method:        http.MethodPost,
		URL:           endpoint,
		Header:        withContentType(executor.authHeaders(snapshot.ProviderIdempotencyKey), writer.FormDataContentType()),
		Body:          bytes.NewReader(body.Bytes()),
		ContentLength: int64(body.Len()),
	}, nil
}

// addImageCount preserves an omitted count when the intermediate request marks
// it as auto. Native-mode callers leave the default to the upstream; local
// count policy freezes auto to exact before the provider request is built.
func addImageCount(fields map[string]any, request media.Request) {
	if request.ImageContract != nil && request.ImageContract.Output.Count.Mode == "auto" {
		return
	}
	fields["n"] = request.Output.Count
}

// boundedBody prevents multipart encoding from growing beyond the configured
// request budget. multipart.Writer propagates this error while it is copying
// an input stream, so later inputs are never opened after the budget is full.
type boundedBody struct {
	buffer bytes.Buffer
	limit  int64
}

func newBoundedBody(limit int64) *boundedBody {
	return &boundedBody{limit: limit}
}

func (body *boundedBody) Write(data []byte) (int, error) {
	if body == nil || body.limit < 0 {
		return 0, httpx.ErrRequestTooLarge
	}
	if int64(body.buffer.Len()) > body.limit || int64(len(data)) > body.limit-int64(body.buffer.Len()) {
		return 0, httpx.ErrRequestTooLarge
	}
	return body.buffer.Write(data)
}

func (body *boundedBody) Len() int {
	if body == nil {
		return 0
	}
	return body.buffer.Len()
}

func (body *boundedBody) Bytes() []byte {
	if body == nil {
		return nil
	}
	return body.buffer.Bytes()
}

func (executor *Executor) submitResponseOutcome(exchange httpx.Exchange, snapshot provider.ExecutionSnapshot) provider.Submission {
	if !exchange.SuccessfulStatus() {
		return executor.httpSubmissionFailure(exchange)
	}
	response, err := decodeImageExchange(exchange)
	if err != nil {
		return ambiguousSubmission("invalid_success_response", err, exchange)
	}
	if response.Error != nil {
		return ambiguousSubmission("provider_success_error", errors.New("provider returned an error object"), exchange)
	}
	if len(response.Data) > 0 && exchange.StatusCode != http.StatusAccepted {
		response.RequestID = firstNonEmpty(exchange.RequestID, response.RequestID)
		completion, completionErr := executor.completion(response, snapshot)
		if completionErr != nil {
			return ambiguousSubmission("invalid_success_output", completionErr, exchange)
		}
		return provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}
	}
	remoteID := firstNonEmpty(response.TaskID, response.ID)
	if remoteID != "" && (isPendingStatus(response.Status) || exchange.StatusCode == http.StatusAccepted) {
		return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{
			ID: remoteID, ProviderRequestID: exchange.RequestID,
		}}
	}
	return ambiguousSubmission("missing_image_output", errors.New("provider response contained neither output nor task identity"), exchange)
}

func (executor *Executor) submitTransportOutcome(exchange httpx.Exchange) provider.Submission {
	if exchange.Stage == provider.ExchangeBeforeRequestWrite && !exchange.BodyLimited {
		return notSent(provider.FailureTransport, transportCode(exchange), exchange.Err)
	}
	return ambiguousSubmission(transportCode(exchange), exchange.Err, exchange)
}

func (executor *Executor) httpSubmissionFailure(exchange httpx.Exchange) provider.Submission {
	failure := httpFailure(exchange, "submit")
	if failure.Retry == provider.RetryReconcile {
		return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
	}
	return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
}

func (executor *Executor) pollResponseOutcome(exchange httpx.Exchange, operation provider.OperationContext) provider.PollResult {
	if !exchange.SuccessfulStatus() {
		if exchange.StatusCode >= 500 || exchange.StatusCode == http.StatusNotFound || exchange.StatusCode == http.StatusTooManyRequests {
			failure := httpFailure(exchange, "poll")
			failure.Retry = provider.RetryReconcile
			failure.Liability = provider.LiabilityPossible
			failure.Stage = exchange.Stage
			return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: failure, RetryAfter: exchange.RetryAfter}
		}
		failure := httpFailure(exchange, "poll")
		failure.Retry = provider.RetryNone
		return provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
	}
	response, err := decodeImageExchange(exchange)
	if err != nil {
		return pollAmbiguousWithExchange("invalid_poll_response", err, exchange)
	}
	status := strings.ToLower(strings.TrimSpace(response.Status))
	if status == "canceled" || status == "cancelled" {
		return provider.PollResult{Disposition: provider.PollFailed, Failure: &provider.Failure{
			Class: provider.FailureCanceled, Code: "provider_task_canceled", Message: "provider task canceled",
			Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: exchange.Stage,
		}}
	}
	if isFailedStatus(response.Status) || response.Error != nil {
		return provider.PollResult{Disposition: provider.PollFailed, Failure: exchange.DecorateFailure(&provider.Failure{
			Class: provider.FailureProvider, Code: "provider_task_failed", Message: "provider task failed",
			Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: exchange.Stage,
		})}
	}
	if exchange.StatusCode == http.StatusAccepted {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	}
	if len(response.Data) > 0 {
		response.RequestID = firstNonEmpty(exchange.RequestID, response.RequestID)
		completion, completionErr := executor.completion(response, operation.Execution)
		if completionErr != nil {
			return pollAmbiguousWithExchange("invalid_poll_output", completionErr, exchange)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	}
	if isPendingStatus(status) || status == "" && firstNonEmpty(response.TaskID, response.ID) != "" {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	}

	return pollAmbiguousWithExchange("unknown_poll_status", errors.New("provider returned an unknown task status"), exchange)
}

func (executor *Executor) pollTransportOutcome(exchange httpx.Exchange) provider.PollResult {
	return pollAmbiguousWithExchange(transportCode(exchange), exchange.Err, exchange)
}

func (executor *Executor) completion(response imageResponse, snapshot provider.ExecutionSnapshot) (*provider.Completion, error) {
	outputs := make([]provider.OutputSource, 0, len(response.Data))
	revisedPrompt := ""
	for index, item := range response.Data {
		if revisedPrompt == "" {
			revisedPrompt = item.RevisedPrompt
		}
		outputMediaType := requestedImageMediaType(snapshot.Request)
		if outputMediaType == "" {
			outputMediaType = formatMediaType(response.OutputFormat)
		}
		output, err := outputSource(item, executor.maxOutputBytes, outputMediaType, snapshot)
		if err != nil {
			for _, created := range outputs {
				if created.Inline != nil {
					_ = created.Inline.Close()
				}
			}
			return nil, fmt.Errorf("output %d: %w", index, err)
		}
		outputs = append(outputs, output)
	}
	if len(outputs) == 0 {
		return nil, errors.New("no image outputs")
	}
	quantity := int64(len(outputs))
	return &provider.Completion{
		Outputs:           outputs,
		RevisedPrompt:     provider.RedactResponseText(revisedPrompt),
		ProviderRequestID: response.RequestID,
		TokenUsage:        response.Usage.toTokenUsage(),
		NativeResponse:    response.nativeResponse(executor.protocol),
		UsageMeasurements: []media.UsageMeasurement{{
			Unit: "image", Quantity: quantity,
		}},
	}, nil
}

func outputSource(item imageData, maxBytes int64, requestedMediaType string, snapshot provider.ExecutionSnapshot) (provider.OutputSource, error) {
	nativeFormat := snapshot.ProcessingPolicy.Media.OutputFormatMode == "NATIVE"
	mediaType := imageMediaType(firstNonEmpty(requestedMediaType, item.MediaType))
	if nativeFormat {
		mediaType = imageMediaType(firstNonEmpty(item.MediaType, requestedMediaType))
	}
	link := strings.TrimSpace(item.URL)
	hasBytes := strings.TrimSpace(item.B64JSON) != ""
	if link != "" && (!hasBytes || snapshot.CanReturnImageURL(mediaType)) {
		if media.ValidDirectImageURL(link) {
			remoteMediaType := mediaType
			if nativeFormat && strings.TrimSpace(item.MediaType) == "" && !snapshot.CanReturnImageURL(mediaType) {
				remoteMediaType = "image/unknown"
			}
			return provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: remoteMediaType, URL: link}, nil
		}
		if !hasBytes {
			return provider.OutputSource{}, errors.New("provider output URL is invalid")
		}
	}
	if hasBytes {
		decoded, err := decodeBase64(item.B64JSON, maxBytes)
		if err != nil {
			return provider.OutputSource{}, err
		}
		if nativeFormat && strings.TrimSpace(item.MediaType) == "" {
			if detected := http.DetectContentType(decoded); strings.HasPrefix(detected, "image/") {
				mediaType = detected
			} else if looksLikeSVGBytes(decoded) {
				mediaType = "image/svg+xml"
			}
		}
		return provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: mediaType, Inline: io.NopCloser(bytes.NewReader(decoded))}, nil
	}
	return provider.OutputSource{}, errors.New("image output has neither b64_json nor url")
}

type imageResponse struct {
	Created      int64       `json:"created"`
	Background   string      `json:"background"`
	OutputFormat string      `json:"output_format"`
	Quality      string      `json:"quality"`
	Size         string      `json:"size"`
	ID           string      `json:"id"`
	TaskID       string      `json:"task_id"`
	Status       string      `json:"status"`
	Data         []imageData `json:"data"`
	Error        *apiError   `json:"error"`
	Usage        imageUsage  `json:"usage"`
	RequestID    string      `json:"request_id"`
	raw          map[string]json.RawMessage
	streamEvents []map[string]json.RawMessage
}

type imageData struct {
	URL           string `json:"url"`
	B64JSON       string `json:"b64_json"`
	MediaType     string `json:"mime_type"`
	RevisedPrompt string `json:"revised_prompt"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Type    string `json:"type"`
}

type imageUsage struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	TotalTokens  *int64 `json:"total_tokens"`
}

func (usage imageUsage) toTokenUsage() *media.TokenUsage {
	input, output, total := validTokenPointer(usage.InputTokens), validTokenPointer(usage.OutputTokens), validTokenPointer(usage.TotalTokens)
	if input == nil && output == nil && total == nil {
		return nil
	}
	return &media.TokenUsage{InputTokens: input, OutputTokens: output, TotalTokens: total}
}

func validTokenPointer(value *int64) *int64 {
	if value == nil || *value < 0 {
		return nil
	}
	copy := *value
	return &copy
}

func decodeImageResponse(body []byte) (imageResponse, error) {
	var response imageResponse
	if len(bytes.TrimSpace(body)) == 0 {
		return response, errors.New("empty provider response")
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return response, errors.New("provider response is not valid JSON")
	}
	_ = json.Unmarshal(body, &response.raw)
	return response, nil
}

func decodeImageExchange(exchange httpx.Exchange) (imageResponse, error) {
	if exchange.IsEventStream() {
		return decodeImageStream(exchange.Body)
	}
	return decodeImageResponse(exchange.Body)
}

func (response imageResponse) nativeResponse(protocol string) *media.ProtocolPayload {
	if len(response.streamEvents) > 0 {
		encoded, _ := json.Marshal(response.streamEvents)
		encoded, _ = provider.SanitizeResponseMetadata(encoded)
		bindings := make([]media.ProtocolImageBinding, len(response.streamEvents))
		for index := range response.streamEvents {
			bindings[index] = media.ProtocolImageBinding{Pointer: fmt.Sprintf("/%d", index), Index: index}
		}
		return &media.ProtocolPayload{Protocol: protocol, Body: encoded, Stream: true, Images: bindings}
	}
	// Preserve native extensions without retaining output locations or bytes.
	// Artifact projection supplies those fields again after durable completion.
	body := make(map[string]json.RawMessage, len(response.raw))
	for name, value := range response.raw {
		body[name] = value
	}
	var data []map[string]json.RawMessage
	_ = json.Unmarshal(response.raw["data"], &data)
	if len(data) != len(response.Data) {
		data = make([]map[string]json.RawMessage, len(response.Data))
	}
	bindings := make([]media.ProtocolImageBinding, len(response.Data))
	for index, item := range response.Data {
		if data[index] == nil {
			data[index] = make(map[string]json.RawMessage)
			if item.RevisedPrompt != "" {
				data[index]["revised_prompt"], _ = json.Marshal(item.RevisedPrompt)
			}
		}
		delete(data[index], "b64_json")
		delete(data[index], "url")
		bindings[index] = media.ProtocolImageBinding{Pointer: fmt.Sprintf("/data/%d", index), Index: index}
	}
	encodedData, _ := json.Marshal(data)
	body["data"] = encodedData
	encoded, _ := json.Marshal(body)
	encoded, _ = provider.SanitizeResponseMetadata(encoded)
	return &media.ProtocolPayload{Protocol: protocol, Body: encoded, Images: bindings}
}

func decodeBase64(value string, maxBytes int64) ([]byte, error) {
	value = strings.TrimSpace(value)
	if prefix := strings.Index(value, ","); strings.HasPrefix(strings.ToLower(value), "data:") && prefix >= 0 {
		value = value[prefix+1:]
	}
	value = strings.TrimSpace(value)
	decodedLen := base64.StdEncoding.DecodedLen(len(value))
	if int64(decodedLen) > maxBytes {
		return nil, httpx.ErrResponseTooLarge
	}
	decoded := make([]byte, decodedLen)
	count, err := base64.StdEncoding.Decode(decoded, []byte(value))
	if err != nil {
		// Some relays omit padding. Accept the raw standard variant, still
		// bounded by maxBytes.
		rawLen := base64.RawStdEncoding.DecodedLen(len(value))
		if int64(rawLen) > maxBytes {
			return nil, httpx.ErrResponseTooLarge
		}
		decoded = make([]byte, rawLen)
		count, err = base64.RawStdEncoding.Decode(decoded, []byte(value))
		if err != nil {
			return nil, errors.New("image output is not valid Base64")
		}
	}
	return decoded[:count], nil
}

func addOpenAIOptions(body map[string]any, request media.Request) {
	if request.Output.Width > 0 && request.Output.Height > 0 {
		body["size"] = strconv.Itoa(request.Output.Width) + "x" + strconv.Itoa(request.Output.Height)
	}
	if request.Output.Quality != "" {
		body["quality"] = request.Output.Quality
	}
	for _, name := range openAIProviderOptionNames {
		if value, ok := request.ProviderOptions[name]; ok {
			var decoded any
			if json.Unmarshal(value, &decoded) == nil {
				body[name] = decoded
			}
		}
	}
}

func (executor *Executor) addOptions(body map[string]any, request media.Request) {
	addOpenAIOptions(body, request)
	if executor.protocol != "MEDIA2API" {
		return
	}
	if _, hasResponseFormat := body["response_format"]; !hasResponseFormat {
		switch strings.ToUpper(strings.TrimSpace(request.RequestedDelivery)) {
		case "URL":
			body["response_format"] = "url"
		case "BASE64":
			body["response_format"] = "b64_json"
		}
	}
	if _, hasSize := body["size"]; !hasSize {
		if request.Output.AspectRatio != "" {
			body["aspect_ratio"] = request.Output.AspectRatio
		}
		if raw, ok := request.ProviderOptions["image_size"]; ok {
			var value string
			if json.Unmarshal(raw, &value) == nil {
				body["image_size"] = value
			}
		}
	}
	if request.NegativePrompt != "" {
		body["negative_prompt"] = request.NegativePrompt
	}
}

func (executor *Executor) authHeaders(idempotencyKey string) http.Header {
	header := cloneHeader(executor.headers)
	if executor.apiKey != "" && header.Get("Authorization") == "" {
		header.Set("Authorization", "Bearer "+executor.apiKey)
	}
	if idempotencyKey != "" && header.Get("Idempotency-Key") == "" {
		header.Set("Idempotency-Key", idempotencyKey)
	}
	header.Set("Accept", "application/json")
	executor.applyProtocolHeader(header)
	return header
}

func (executor *Executor) applyProtocolHeader(header http.Header) {
	// A relay can expose both adapters on the same paths. The frozen route,
	// never a caller-supplied header rule, selects its request semantics.
	header.Set("X-Media2API-Protocol", executor.protocol)
}

func (executor *Executor) validateIdentity(snapshot provider.CapabilitySnapshot) error {
	revision := AdapterRevision
	if executor.protocol == "MEDIA2API" {
		revision = Media2APIAdapterRevision
	}
	if snapshot.Protocol != executor.protocol || snapshot.AdapterRevision != revision || snapshot.TemplateRevision != "" {
		return fmt.Errorf("frozen route does not match %s adapter %s", executor.protocol, revision)
	}
	return nil
}

func (executor *Executor) operationPath(template, operationID string) (string, error) {
	if strings.TrimSpace(template) == "" {
		return "", errors.New("operation path template is empty")
	}
	if strings.Contains(template, "{id}") {
		return strings.ReplaceAll(template, "{id}", url.PathEscape(operationID)), nil
	}
	return strings.TrimRight(template, "/") + "/" + url.PathEscape(operationID), nil
}

func httpFailure(exchange httpx.Exchange, operation string) *provider.Failure {
	return exchange.HTTPFailure(operation)
}

func ambiguousSubmission(code string, cause error, exchange httpx.Exchange) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: exchange.DecorateFailure(&provider.Failure{
		Class: provider.FailureProvider, Code: code, Message: safeMessage(cause),
		Retry: provider.RetryReconcile, RetryAfter: exchange.RetryAfter,
		Liability: provider.LiabilityPossible, Stage: nonBeforeStage(exchange.Stage), ExchangeID: exchange.RequestID,
	})}
}

func notSent(class provider.FailureClass, code string, cause error) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{
		Class: class, Code: code, Message: safeMessage(cause), Retry: provider.RetrySameAttempt,
		Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
	}}
}

func pollAmbiguous(code string, cause error, stage provider.ExchangeStage) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: &provider.Failure{
		Class: provider.FailureInternal, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: nonBeforeStage(stage),
	}}
}

func pollAmbiguousWithExchange(code string, cause error, exchange httpx.Exchange) provider.PollResult {
	result := pollAmbiguous(code, cause, exchange.Stage)
	result.RetryAfter = exchange.RetryAfter
	result.Failure.ExchangeID = exchange.RequestID
	result.Failure = exchange.DecorateFailure(result.Failure)
	return result
}

func cancellationAmbiguous(code string, cause error) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: &provider.Failure{
		Class: provider.FailureTransport, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile,
		Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted,
	}}
}

func transportCode(exchange httpx.Exchange) string {
	if errors.Is(exchange.Err, httpx.ErrRequestTooLarge) {
		return "request_too_large"
	}
	if errors.Is(exchange.Err, httpx.ErrResponseTooLarge) {
		return "response_too_large"
	}
	if errors.Is(exchange.Err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(exchange.Err, context.Canceled) {
		return "canceled"
	}
	if exchange.Redirected {
		return "redirect_rejected"
	}
	return "transport_failed"
}

func nonBeforeStage(stage provider.ExchangeStage) provider.ExchangeStage {
	if stage == provider.ExchangeBeforeRequestWrite {
		return provider.ExchangeRequestWriteStarted
	}
	return stage
}

func safeMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "provider exchange canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "provider exchange timed out"
	}
	return "provider request could not be completed"
}

func imageMediaType(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "image/") {
		return value
	}
	return defaultImageMIME
}

func requestedImageMediaType(request media.Request) string {
	var format string
	_ = json.Unmarshal(request.ProviderOptions["output_format"], &format)
	return formatMediaType(format)
}

func formatMediaType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	case "svg", "svg+xml":
		return "image/svg+xml"
	default:
		return ""
	}
}

func looksLikeSVGBytes(data []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\uFEFF")))
	if bytes.HasPrefix(trimmed, []byte("<?xml")) {
		if end := bytes.Index(trimmed, []byte("?>")); end >= 0 {
			trimmed = bytes.TrimSpace(trimmed[end+2:])
		}
	}
	return len(trimmed) >= 4 && strings.EqualFold(string(trimmed[:4]), "<svg")
}

func safeFilename(value string, index int, mediaType string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "/\\\x00\r\n") {
		extension := ".bin"
		if strings.HasSuffix(strings.ToLower(mediaType), "png") {
			extension = ".png"
		} else if strings.HasSuffix(strings.ToLower(mediaType), "jpeg") || strings.HasSuffix(strings.ToLower(mediaType), "jpg") {
			extension = ".jpg"
		} else if strings.HasSuffix(strings.ToLower(mediaType), "webp") {
			extension = ".webp"
		}
		return fmt.Sprintf("input-%d%s", index, extension)
	}
	return value
}

func withContentType(header http.Header, contentType string) http.Header {
	header = cloneHeader(header)
	header.Set("Content-Type", contentType)
	return header
}

func cloneHeader(source http.Header) http.Header {
	if source == nil {
		return make(http.Header)
	}
	return source.Clone()
}

func validMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodPut:
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func isPendingStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "queued", "pending", "processing", "running", "in_progress", "submitted":
		return true
	default:
		return false
	}
}

func isFailedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error", "cancelled", "canceled", "rejected":
		return true
	default:
		return false
	}
}

var _ provider.Executor = (*Executor)(nil)
