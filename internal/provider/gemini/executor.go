// Package gemini implements Google's Gemini native image generation protocol
// and the response shapes commonly exposed by Gemini-compatible relays.
package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

const (
	defaultBaseURL      = "https://generativelanguage.googleapis.com"
	defaultAPIVersion   = "v1beta"
	defaultPollPath     = "/v1beta/tasks/{id}"
	defaultMaxInput     = 64 << 20
	defaultMaxOutput    = 64 << 20
	defaultImageMIME    = "image/png"
	defaultPollMethod   = http.MethodGet
	defaultCancelMethod = http.MethodPost
)

var (
	ErrInputResolverUnavailable = errors.New("Gemini image input resolver is unavailable")
	ErrUnsupportedOperation     = errors.New("Gemini image operation is unsupported")
)

// Input and InputResolver are kept as aliases for package-level compatibility;
// the shared provider seam lets every provider protocol use one resolver.
type Input = provider.Input
type InputResolver = provider.InputResolver

type Config struct {
	BaseURL          string
	APIVersion       string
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
	baseURL          string
	apiVersion       string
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
	if strings.TrimSpace(config.BaseURL) == "" {
		config.BaseURL = defaultBaseURL
	}
	if _, err := httpx.JoinURL(config.BaseURL, "/health"); err != nil {
		return nil, fmt.Errorf("Gemini base URL: %w", err)
	}
	if strings.TrimSpace(config.APIVersion) == "" {
		config.APIVersion = defaultAPIVersion
	}
	config.APIVersion = strings.Trim(config.APIVersion, "/")
	if !validAPIVersion(config.APIVersion) {
		return nil, fmt.Errorf("Gemini API version is invalid")
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = defaultMaxInput
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = defaultMaxOutput
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("Gemini image byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{
			MaxRequestBytes:  config.MaxInputBytes,
			MaxResponseBytes: config.MaxOutputBytes,
			UserAgent:        "media2api/gemini",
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
		return nil, fmt.Errorf("Gemini poll method is invalid")
	}
	if strings.TrimSpace(config.CancelMethod) == "" {
		config.CancelMethod = defaultCancelMethod
	}
	if !validMethod(config.CancelMethod) {
		return nil, fmt.Errorf("Gemini cancel method is invalid")
	}
	return &Executor{
		baseURL:          strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"),
		apiVersion:       config.APIVersion,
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
	if snapshot.Protocol != "" && snapshot.Protocol != "GEMINI" {
		return notSent(provider.FailureInvalidRequest, "protocol_mismatch", errors.New("protocol is not GEMINI"))
	}
	decision := executor.PlanSubmission(snapshot.Capability())
	if err := decision.Validate(); err != nil {
		return notSent(provider.FailureInternal, "invalid_capability_decision", err)
	}
	if !decision.IsLossless() {
		return capabilityNotSent(*decision.Issue)
	}
	if snapshot.Request.ImageContract != nil {
		projected, err := snapshot.Request.ProjectImageProtocol("GEMINI", snapshot.UpstreamModelID)
		if err != nil {
			return notSent(provider.FailureInvalidRequest, "image_conversion_failed", err)
		}
		snapshot.Request = projected
	}
	if snapshot.Request.Kind != media.KindImage {
		return notSent(provider.FailureInvalidRequest, "image_kind_required", errors.New("Gemini image generation accepts image Jobs only"))
	}
	if snapshot.Request.Operation != media.OperationGenerate && snapshot.Request.Operation != media.OperationEdit {
		return notSent(provider.FailureInvalidRequest, "unsupported_operation", ErrUnsupportedOperation)
	}

	body, err := executor.requestBody(ctx, snapshot)
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "request_build_failed", err)
	}
	endpoint, err := executor.generateURL(snapshot)
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "invalid_endpoint", err)
	}
	body, err = provider.ApplyRequestBody(snapshot, "GEMINI", body)
	if err != nil {
		return notSent(provider.FailureInvalidRequest, "request_rules_failed", err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return notSent(provider.FailureInternal, "request_encode_failed", err)
	}
	request := httpx.Request{
		Method:        http.MethodPost,
		URL:           endpoint,
		Header:        withContentType(executor.authHeaders(snapshot.ProviderIdempotencyKey), "application/json"),
		Body:          bytes.NewReader(encoded),
		ContentLength: int64(len(encoded)),
	}
	snapshot.ProcessingPolicy.Request.ApplyHeaders(request.Header)
	var exchange httpx.Exchange
	var exchangeErr error
	if snapshot.Request.NativeRequest != nil && snapshot.Request.NativeRequest.Stream {
		request.Header.Set("Accept", "text/event-stream")
		prefixOpen := true
		exchange, exchangeErr = executor.http.DoStream(ctx, request, func(ctx context.Context, event provider.StreamEvent) error {
			var frame map[string]any
			if err := json.Unmarshal(event.Data, &frame); err != nil {
				return err
			}
			// Images and terminal frames become visible only after verified
			// Artifact storage. Earlier text chunks may be displayed immediately.
			if nativeFrameNeedsDurability(frame) {
				prefixOpen = false
			}
			if prefixOpen && executor.progress != nil {
				data, err := provider.SanitizeResponseMetadata(event.Data)
				if err != nil {
					return err
				}
				event.Data = data
				if err := executor.progress.Publish(ctx, snapshot, event); err != nil {
					prefixOpen = false
				}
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
	if operation.Execution.Protocol != "" && operation.Execution.Protocol != "GEMINI" {
		return pollAmbiguous("protocol_mismatch", errors.New("protocol is not GEMINI"), provider.ExchangeRequestWriteStarted)
	}
	path, err := operationPath(executor.pollPathTemplate, operation.Remote.ID)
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
		Header: executor.authHeaders(""),
	})
	if exchangeErr != nil {
		return pollAmbiguous("http_request_invalid", exchangeErr, provider.ExchangeRequestWriteStarted)
	}
	if exchange.Err != nil {
		return pollAmbiguousWithExchange(transportCode(exchange), exchange.Err, exchange)
	}
	return executor.pollResponseOutcome(exchange, operation)
}

// Reconcile investigates only the Remote Operation already attached to the
// Attempt. Gemini image endpoints do not expose a portable lookup by the
// gateway idempotency key, so missing remote evidence requires review.
func (executor *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := request.Validate(); err != nil {
		return provider.NewReviewRequired("invalid_reconciliation_request", err.Error())
	}
	if request.Remote == nil {
		return provider.NewReviewRequired(
			"gemini_reconciliation_lookup_unavailable",
			"Gemini image protocol cannot prove submission state without a Remote Operation ID",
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
			Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite,
		}}
	}
	if executor.cancelPath == "" {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	path, err := operationPath(executor.cancelPath, operation.Remote.ID)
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

func (executor *Executor) requestBody(ctx context.Context, snapshot provider.ExecutionSnapshot) (map[string]any, error) {
	if snapshot.Request.NativeRequest != nil {
		return executor.nativeRequestBody(ctx, snapshot)
	}
	parts := make([]any, 0, 1+len(snapshot.Request.Inputs))
	var inputBytes int64
	if snapshot.Request.Prompt != "" {
		parts = append(parts, map[string]any{"text": snapshot.Request.Prompt})
	}
	if snapshot.Request.NegativePrompt != "" {
		parts = append(parts, map[string]any{"text": "Negative prompt: " + snapshot.Request.NegativePrompt})
	}
	for index, reference := range snapshot.Request.Inputs {
		if _, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, reference, false, true); err != nil {
			return nil, fmt.Errorf("image input %d: %w", index, err)
		}
		if executor.inputResolver == nil {
			return nil, ErrInputResolverUnavailable
		}
		remaining := executor.maxInputBytes - inputBytes
		if remaining < 1 {
			return nil, fmt.Errorf("read image input %d: %w", index, httpx.ErrRequestTooLarge)
		}
		input, err := executor.inputResolver.Open(ctx, snapshot, reference)
		if err != nil {
			return nil, fmt.Errorf("open image input %d: %w", index, err)
		}
		if input.Reader == nil {
			return nil, fmt.Errorf("image input %d has no reader", index)
		}
		func() {
			defer func() {
				if closeErr := input.Reader.Close(); err == nil && closeErr != nil {
					err = closeErr
				}
			}()
			// Keep a single raw-input budget across all images. This bounds both
			// per-image allocation and the retained base64 parts for multi-input
			// requests; the final HTTP client still enforces encoded JSON size.
			data, readErr := io.ReadAll(io.LimitReader(input.Reader, remaining+1))
			if readErr != nil {
				err = readErr
				return
			}
			if int64(len(data)) > remaining {
				err = httpx.ErrRequestTooLarge
				return
			}
			inputBytes += int64(len(data))
			parts = append(parts, map[string]any{"inlineData": map[string]any{
				"mimeType": inputMediaType(input.MediaType),
				"data":     base64.StdEncoding.EncodeToString(data),
			}})
		}()
		if err != nil {
			return nil, fmt.Errorf("read image input %d: %w", index, err)
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("Gemini request requires a prompt or image input")
	}
	generationConfig := map[string]any{
		"responseModalities": []string{"TEXT", "IMAGE"},
		"candidateCount":     snapshot.Request.Output.Count,
	}
	if snapshot.Request.Output.AspectRatio != "" {
		generationConfig["imageConfig"] = map[string]any{"aspectRatio": snapshot.Request.Output.AspectRatio}
	}
	addOptions(generationConfig, snapshot.Request.ProviderOptions)
	return map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": parts}},
		"generationConfig": generationConfig,
	}, nil
}

func (executor *Executor) generateURL(snapshot provider.ExecutionSnapshot) (string, error) {
	model := url.PathEscape(snapshot.UpstreamModelID)
	version := executor.apiVersion
	if native := snapshot.Request.NativeRequest; native != nil && native.APIVersion != "" {
		version = native.APIVersion
	}
	path := "/" + version + "/models/" + model + ":generateContent"
	if snapshot.Request.NativeRequest != nil && snapshot.Request.NativeRequest.Stream {
		path = "/" + version + "/models/" + model + ":streamGenerateContent"
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, path)
	if err != nil {
		return "", err
	}
	if snapshot.Request.NativeRequest != nil && snapshot.Request.NativeRequest.Stream {
		parsed, err := url.Parse(endpoint)
		if err != nil {
			return "", err
		}
		query := parsed.Query()
		query.Set("alt", "sse")
		parsed.RawQuery = query.Encode()
		endpoint = parsed.String()
	}
	return endpoint, nil
}

func (executor *Executor) submitResponseOutcome(exchange httpx.Exchange, snapshot provider.ExecutionSnapshot) provider.Submission {
	if !exchange.SuccessfulStatus() {
		return httpSubmissionFailure(exchange)
	}
	if exchange.StatusCode != http.StatusAccepted && snapshot.Request.NativeRequest != nil && (snapshot.Request.NativeRequest.Stream || hasNativeContentResponse(exchange.Body)) {
		body := exchange.Body
		var err error
		if snapshot.Request.NativeRequest.Stream {
			body, err = decodeNativeStream(body)
		}
		if err != nil {
			return ambiguousSubmission("invalid_stream_response", err, exchange)
		}
		completion, err := nativeCompletion(body, executor.maxOutputBytes, exchange.RequestID, snapshot.Request.NativeRequest.Stream)
		if err != nil {
			return ambiguousSubmission("invalid_native_response", err, exchange)
		}
		return provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}
	}
	response, err := decodeResponse(exchange.Body)
	if err != nil {
		return ambiguousSubmission("invalid_success_response", err, exchange)
	}
	if response.Error != nil {
		return ambiguousSubmission("provider_success_error", errors.New("provider returned an error object"), exchange)
	}
	if len(response.imageItems()) > 0 && exchange.StatusCode != http.StatusAccepted {
		response.RequestID = firstNonEmpty(exchange.RequestID, response.RequestID)
		items := response.imageItems()
		if snapshot.Request.Output.Count > 0 && len(items) > snapshot.Request.Output.Count {
			return ambiguousSubmission("too_many_image_outputs", errors.New("provider returned more outputs than requested"), exchange)
		}
		completion, completionErr := response.completion(executor.maxOutputBytes)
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
	return ambiguousSubmission("missing_image_output", errors.New("provider response contained neither image output nor task identity"), exchange)
}

func (executor *Executor) submitTransportOutcome(exchange httpx.Exchange) provider.Submission {
	if exchange.Stage == provider.ExchangeBeforeRequestWrite && !exchange.BodyLimited {
		return notSent(provider.FailureTransport, transportCode(exchange), exchange.Err)
	}
	return ambiguousSubmission(transportCode(exchange), exchange.Err, exchange)
}

func (executor *Executor) pollResponseOutcome(exchange httpx.Exchange, operation provider.OperationContext) provider.PollResult {
	if !exchange.SuccessfulStatus() {
		if exchange.StatusCode >= 500 || exchange.StatusCode == http.StatusNotFound || exchange.StatusCode == http.StatusTooManyRequests {
			failure := httpFailure(exchange, "poll")
			failure.Retry = provider.RetryReconcile
			failure.Liability = provider.LiabilityPossible
			return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: failure, RetryAfter: exchange.RetryAfter}
		}
		failure := httpFailure(exchange, "poll")
		failure.Retry = provider.RetryNone
		return provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
	}
	if exchange.StatusCode != http.StatusAccepted && (operation.Execution.Request.ImageContract != nil || operation.Execution.Request.NativeRequest != nil) && hasNativeContentResponse(exchange.Body) {
		completion, err := nativeCompletion(exchange.Body, executor.maxOutputBytes, exchange.RequestID, false)
		if err != nil {
			return pollAmbiguousWithExchange("invalid_native_response", err, exchange)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	}
	response, err := decodeResponse(exchange.Body)
	if err != nil {
		return pollAmbiguousWithExchange("invalid_poll_response", err, exchange)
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
	if len(response.imageItems()) > 0 {
		response.RequestID = firstNonEmpty(exchange.RequestID, response.RequestID)
		if operation.Execution.Request.Output.Count > 0 && len(response.imageItems()) > operation.Execution.Request.Output.Count {
			return pollAmbiguousWithExchange("too_many_image_outputs", errors.New("provider returned more outputs than requested"), exchange)
		}
		completion, completionErr := response.completion(executor.maxOutputBytes)
		if completionErr != nil {
			return pollAmbiguousWithExchange("invalid_poll_output", completionErr, exchange)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	}
	if isPendingStatus(response.Status) || response.Status == "" && firstNonEmpty(response.TaskID, response.ID) != "" {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	}

	return pollAmbiguousWithExchange("unknown_poll_status", errors.New("provider returned an unknown task status"), exchange)
}

type responseEnvelope struct {
	ID            string           `json:"id"`
	TaskID        string           `json:"task_id"`
	Status        string           `json:"status"`
	Candidates    []candidate      `json:"candidates"`
	Generated     []generatedImage `json:"generatedImages"`
	Predictions   []prediction     `json:"predictions"`
	Error         *apiError        `json:"error"`
	RequestID     string           `json:"request_id"`
	UsageMetadata usageMetadata    `json:"usageMetadata"`
}

type candidate struct {
	Content candidateContent `json:"content"`
}

type candidateContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text            string     `json:"text"`
	InlineData      *imageData `json:"inlineData"`
	InlineDataSnake *imageData `json:"inline_data"`
}

type imageData struct {
	MIMEType        string `json:"mimeType"`
	MIMETypeSnake   string `json:"mime_type"`
	Data            string `json:"data"`
	ImageBytes      string `json:"imageBytes"`
	ImageBytesSnake string `json:"image_bytes"`
}

type generatedImage struct {
	Image                   *imageData `json:"image"`
	BytesBase64Encoded      string     `json:"bytesBase64Encoded"`
	BytesBase64EncodedSnake string     `json:"bytes_base64_encoded"`
	MIMEType                string     `json:"mimeType"`
	MIMETypeSnake           string     `json:"mime_type"`
}

type prediction struct {
	BytesBase64Encoded      string `json:"bytesBase64Encoded"`
	BytesBase64EncodedSnake string `json:"bytes_base64_encoded"`
	MIMEType                string `json:"mimeType"`
	MIMETypeSnake           string `json:"mime_type"`
}

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

type usageMetadata struct {
	PromptTokenCount     *int64 `json:"promptTokenCount"`
	CandidatesTokenCount *int64 `json:"candidatesTokenCount"`
	TotalTokenCount      *int64 `json:"totalTokenCount"`
}

func decodeResponse(body []byte) (responseEnvelope, error) {
	var response responseEnvelope
	if len(bytes.TrimSpace(body)) == 0 {
		return response, errors.New("empty provider response")
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return response, errors.New("provider response is not valid JSON")
	}
	return response, nil
}

func (response responseEnvelope) imageItems() []imageData {
	items := make([]imageData, 0)
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.InlineData != nil {
				items = append(items, *part.InlineData)
			}
			if part.InlineDataSnake != nil {
				items = append(items, *part.InlineDataSnake)
			}
		}
	}
	for _, generated := range response.Generated {
		if generated.Image != nil {
			items = append(items, *generated.Image)
			continue
		}
		if encoded := firstNonEmpty(generated.BytesBase64Encoded, generated.BytesBase64EncodedSnake); encoded != "" {
			items = append(items, imageData{
				Data:     encoded,
				MIMEType: firstNonEmpty(generated.MIMEType, generated.MIMETypeSnake),
			})
		}
	}
	for _, prediction := range response.Predictions {
		items = append(items, imageData{Data: firstNonEmpty(prediction.BytesBase64Encoded, prediction.BytesBase64EncodedSnake), MIMEType: firstNonEmpty(prediction.MIMEType, prediction.MIMETypeSnake)})
	}
	return items
}

func (response responseEnvelope) completion(maxBytes int64) (*provider.Completion, error) {
	items := response.imageItems()
	outputs := make([]provider.OutputSource, 0, len(items))
	for index, item := range items {
		encoded := firstNonEmpty(item.Data, item.ImageBytes, item.ImageBytesSnake)
		decoded, err := decodeBase64(encoded, maxBytes)
		if err != nil {
			for _, output := range outputs {
				if output.Inline != nil {
					_ = output.Inline.Close()
				}
			}
			return nil, fmt.Errorf("image output %d: %w", index, err)
		}
		if len(decoded) == 0 {
			return nil, fmt.Errorf("image output %d is empty", index)
		}
		outputs = append(outputs, provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: imageMediaType(firstNonEmpty(item.MIMEType, item.MIMETypeSnake)), Inline: io.NopCloser(bytes.NewReader(decoded))})
	}
	if len(outputs) == 0 {
		return nil, errors.New("no image outputs")
	}
	tokenUsage := &media.TokenUsage{
		InputTokens:  validTokenPointer(response.UsageMetadata.PromptTokenCount),
		OutputTokens: validTokenPointer(response.UsageMetadata.CandidatesTokenCount),
		TotalTokens:  validTokenPointer(response.UsageMetadata.TotalTokenCount),
	}
	if tokenUsage.InputTokens == nil && tokenUsage.OutputTokens == nil && tokenUsage.TotalTokens == nil {
		tokenUsage = nil
	}
	return &provider.Completion{
		Outputs:           outputs,
		ProviderRequestID: response.RequestID,
		TokenUsage:        tokenUsage,
		UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: int64(len(outputs))}},
	}, nil
}

func validTokenPointer(value *int64) *int64 {
	if value == nil || *value < 0 {
		return nil
	}
	copy := *value
	return &copy
}

func addOptions(config map[string]any, options map[string]json.RawMessage) {
	for _, name := range geminiProviderOptionNames {
		if value, ok := options[name]; ok {
			var decoded any
			if json.Unmarshal(value, &decoded) == nil {
				config[name] = decoded
			}
		}
	}
}

func (executor *Executor) authHeaders(idempotencyKey string) http.Header {
	header := cloneHeader(executor.headers)
	if executor.apiKey != "" && header.Get("x-goog-api-key") == "" && header.Get("Authorization") == "" {
		header.Set("x-goog-api-key", executor.apiKey)
	}
	if idempotencyKey != "" && header.Get("Idempotency-Key") == "" {
		header.Set("Idempotency-Key", idempotencyKey)
	}
	header.Set("Accept", "application/json")
	return header
}

func httpFailure(exchange httpx.Exchange, operation string) *provider.Failure {
	return exchange.HTTPFailure(operation)
}

func httpSubmissionFailure(exchange httpx.Exchange) provider.Submission {
	failure := httpFailure(exchange, "submit")
	if failure.Retry == provider.RetryReconcile {
		return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
	}
	return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
}

func ambiguousSubmission(code string, cause error, exchange httpx.Exchange) provider.Submission {
	failure := &provider.Failure{Class: provider.FailureProvider, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, RetryAfter: exchange.RetryAfter, Liability: provider.LiabilityPossible, Stage: nonBeforeStage(exchange.Stage), ExchangeID: exchange.RequestID}
	var responseError nativeResponseError
	if errors.As(cause, &responseError) {
		failure.PublicStatus, failure.PublicMessage = http.StatusBadGateway, responseError.Error()
	}
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: exchange.DecorateFailure(failure)}
}

func notSent(class provider.FailureClass, code string, cause error) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{Class: class, Code: code, Message: safeMessage(cause), Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
}

func pollAmbiguous(code string, cause error, stage provider.ExchangeStage) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: &provider.Failure{Class: provider.FailureInternal, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: nonBeforeStage(stage)}}
}

func pollAmbiguousWithExchange(code string, cause error, exchange httpx.Exchange) provider.PollResult {
	result := pollAmbiguous(code, cause, exchange.Stage)
	result.RetryAfter = exchange.RetryAfter
	result.Failure.ExchangeID = exchange.RequestID
	result.Failure = exchange.DecorateFailure(result.Failure)
	return result
}

func cancellationAmbiguous(code string, cause error) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: &provider.Failure{Class: provider.FailureTransport, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}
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

func safeMessage(err error) string {
	if err == nil {
		return ""
	}
	var responseError nativeResponseError
	if errors.As(err, &responseError) {
		return responseError.Error()
	}
	if errors.Is(err, context.Canceled) {
		return "provider exchange canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "provider exchange timed out"
	}
	return "provider request could not be completed"
}

func nonBeforeStage(stage provider.ExchangeStage) provider.ExchangeStage {
	if stage == provider.ExchangeBeforeRequestWrite {
		return provider.ExchangeRequestWriteStarted
	}
	return stage
}

func operationPath(template, operationID string) (string, error) {
	if strings.TrimSpace(template) == "" {
		return "", errors.New("operation path template is empty")
	}
	if strings.Contains(template, "{id}") {
		return strings.ReplaceAll(template, "{id}", url.PathEscape(operationID)), nil
	}
	return strings.TrimRight(template, "/") + "/" + url.PathEscape(operationID), nil
}

func decodeBase64(value string, maxBytes int64) ([]byte, error) {
	value = strings.TrimSpace(value)
	if prefix := strings.Index(value, ","); strings.HasPrefix(strings.ToLower(value), "data:") && prefix >= 0 {
		value = value[prefix+1:]
	}
	decodedLen := base64.StdEncoding.DecodedLen(len(value))
	padding := 0
	if strings.HasSuffix(value, "=") {
		padding++
		if strings.HasSuffix(value, "==") {
			padding++
		}
	}
	if int64(decodedLen-padding) > maxBytes {
		return nil, httpx.ErrResponseTooLarge
	}
	decoded := make([]byte, decodedLen)
	count, err := base64.StdEncoding.Decode(decoded, []byte(value))
	if err != nil {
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

func imageMediaType(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "image/") {
		return value
	}
	return defaultImageMIME
}

func inputMediaType(value string) string {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "image/") || lower == "application/pdf" || strings.HasPrefix(lower, "video/") {
		return value
	}
	return defaultImageMIME
}

func cloneHeader(source http.Header) http.Header {
	if source == nil {
		return make(http.Header)
	}
	return source.Clone()
}

func withContentType(header http.Header, contentType string) http.Header {
	header = cloneHeader(header)
	header.Set("Content-Type", contentType)
	return header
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

func validAPIVersion(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' && character != '_' {
			return false
		}
	}
	return true
}

func validMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodPut:
		return true
	default:
		return false
	}
}

var _ provider.Executor = (*Executor)(nil)
