package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/httpcapture"
)

var ErrUsageLogNotFound = errors.New("usage log not found")
var ErrUsageArtifactNotFound = errors.New("usage artifact not found")
var ErrUsageArtifactConflict = errors.New("one or more usage images are no longer eligible for deletion")

// UsageArtifactObject is private storage evidence; it must never be serialized
// into a usage-log response.
type UsageArtifactObject struct {
	ExternalURL    string `json:"-"`
	Store          string
	ObjectKey      string
	MediaType      string
	SizeBytes      int64
	ChecksumSHA256 [32]byte
}

type UsageArtifactReader interface {
	FindUsageArtifact(context.Context, string, string, string) (UsageArtifactObject, error)
}

type UsageLogPageRequest struct {
	ChannelOutcome string
	ScopedPageRequest
	Search, Status, Model, ChannelID, ClientKeyID      string
	DeliveryMode, TimeField                            string
	From, To                                           *time.Time
	IncludeArtifacts, IncludeHidden, ManagedImagesOnly bool
}

type UsageLogQuery struct {
	ChannelOutcome string
	ListQuery
	Search, Model, ChannelID, ClientKeyID, JobID string
	DeliveryMode, TimeField                      string
	Statuses                                     []string
	From, To                                     *time.Time
	IncludeHidden, ManagedImagesOnly             bool
}

type UsageLogHideRequest struct {
	TenantID string
	JobIDs   []string
}

type UsageArtifactIdentity struct {
	JobID      string `json:"job_id"`
	ArtifactID string `json:"artifact_id"`
}

type UsageArtifactDeleteRequest struct {
	TenantID  string
	Artifacts []UsageArtifactIdentity
}

type UsageLogDetailRequest struct{ TenantID, JobID string }

type UsageAttempt struct {
	ID, ChannelID, ChannelName, Protocol, UpstreamModelID, Status string
	Sequence                                                      int
	UpstreamStatus                                                int
	FailureClass, RetryScope, ProviderLiability                   string
	ProviderRequestID, ErrorCode, ErrorMessage                    string
	CreatedAt                                                     time.Time
	SubmittedAt, TerminalAt                                       *time.Time
}

type UsageArtifact struct {
	ID, ContentStatus, RetentionStatus, MediaType, StorageLocation string
	SizeBytes                                                      *int64
	Width, Height                                                  *int
	CreatedAt                                                      time.Time
	ExpiresAt                                                      *time.Time
}

type UsageHTTPExchange struct {
	RequestID, Method, Path                           string
	RequestContentType, RequestBody, RequestBodyState string
	RequestHeaders                                    map[string]string
	Status                                            int
	ContentType, Body, BodyState                      string
	Headers                                           map[string]string
	CreatedAt                                         time.Time
}

type UsageProviderHTTPExchange struct {
	RequestID, AttemptID, Operation, Method, Path        string
	RequestContentType, RequestBody, RequestBodyState    string
	ResponseContentType, ResponseBody, ResponseBodyState string
	RequestHeaders, ResponseHeaders                      map[string]string
	ResponseStatus                                       *int
	CreatedAt                                            time.Time
}

// UsageContractDocument is a bounded, redacted view of a persisted image
// contract. It intentionally does not expose provider-native payloads or
// storage/credential material.
type UsageContractDocument struct {
	Body      string `json:"body"`
	Truncated bool   `json:"truncated"`
}

// Detail records contain selected scalar metadata and persisted image
// contracts. Native payloads and storage documents are not queried.
type UsageLogDetailRecord struct {
	UsageLogRecord
	ErrorCode, ErrorMessage               string
	Prompt                                string
	PromptTruncated                       bool
	Attempts                              []UsageAttempt
	Artifacts                             []UsageArtifact
	Exchanges                             []UsageHTTPExchange
	ProviderExchanges                     []UsageProviderHTTPExchange
	AttemptsTruncated, ArtifactsTruncated bool
	ImageRequest, ImageResult             json.RawMessage
}

type UsageLogDetail struct {
	UsageLog
	ErrorCode, ErrorMessage               string
	Prompt                                string
	PromptTruncated                       bool
	Attempts                              []UsageAttempt
	Artifacts                             []UsageArtifact
	Exchanges                             []UsageHTTPExchange
	ProviderExchanges                     []UsageProviderHTTPExchange
	AttemptsTruncated, ArtifactsTruncated bool
	ImageRequest, ImageResult             *UsageContractDocument
}

// encodeUsageArtifacts converts the repository's internal artifact identities
// into public Operator IDs. It is shared by the detail and optional
// list-page projections so the Media Center never receives raw database IDs.
func encodeUsageArtifacts(artifacts []UsageArtifact) ([]UsageArtifact, error) {
	if len(artifacts) > 100 {
		return nil, fmt.Errorf("usage artifact projection exceeds page limit")
	}
	encoded := make([]UsageArtifact, len(artifacts))
	copy(encoded, artifacts)
	for index := range encoded {
		id, err := EncodeID(encoded[index].ID, IDArtifact)
		if err != nil {
			return nil, err
		}
		encoded[index].ID = id
	}
	return encoded, nil
}

func normalizeUsageFilters(request UsageLogPageRequest) (UsageLogQuery, error) {
	query := UsageLogQuery{ChannelOutcome: request.ChannelOutcome, Search: strings.TrimSpace(request.Search), Model: strings.TrimSpace(request.Model), DeliveryMode: strings.TrimSpace(request.DeliveryMode), TimeField: strings.TrimSpace(request.TimeField), From: request.From, To: request.To, IncludeHidden: request.IncludeHidden, ManagedImagesOnly: request.ManagedImagesOnly}
	if request.ChannelOutcome != "" && (request.ChannelID == "" || (request.ChannelOutcome != "success" && request.ChannelOutcome != "failure")) {
		return query, fmt.Errorf("%w: invalid channel outcome filter", ErrInvalidArgument)
	}
	switch query.DeliveryMode {
	case "", "UPSTREAM_URL", "LOCAL_URL", "OBJECT_URL", "BASE64_DIRECT", "BASE64_STORED", "ARTIFACT":
	default:
		return query, fmt.Errorf("%w: invalid delivery mode filter", ErrInvalidArgument)
	}
	switch query.TimeField {
	case "":
		query.TimeField = "created_at"
	case "created_at", "terminal_at":
	default:
		return query, fmt.Errorf("%w: invalid time field filter", ErrInvalidArgument)
	}
	if len(query.Search) > 256 || len(query.Model) > 128 {
		return query, fmt.Errorf("%w: usage search or model filter is too long", ErrInvalidArgument)
	}
	if request.From != nil && request.To != nil && !request.From.Before(*request.To) {
		return query, fmt.Errorf("%w: from must precede to", ErrInvalidArgument)
	}
	switch request.Status {
	case "", "all":
	case "active":
		query.Statuses = []string{"CREATED", "PREPARING_INPUTS", "QUEUED", "RUNNING", "PROVIDER_PENDING", "STORING_ARTIFACTS", "FINALIZING", "RETRY_WAIT", "RECONCILING", "REVIEW_REQUIRED", "CANCEL_REQUESTED"}
	case "FAILED":
		query.Statuses = []string{"FAILED", "CANCELED"}
	case "CREATED", "PREPARING_INPUTS", "QUEUED", "RUNNING", "PROVIDER_PENDING", "STORING_ARTIFACTS", "FINALIZING", "RETRY_WAIT", "RECONCILING", "CANCEL_REQUESTED", "REVIEW_REQUIRED", "SUCCEEDED", "CANCELED":
		query.Statuses = []string{request.Status}
	default:
		return query, fmt.Errorf("%w: unknown usage status", ErrInvalidArgument)
	}
	for _, filter := range []struct {
		value  string
		kind   IDKind
		target *string
	}{{request.ChannelID, IDChannel, &query.ChannelID}, {request.ClientKeyID, IDClientKey, &query.ClientKeyID}} {
		if filter.value == "" {
			continue
		}
		value, err := DecodeID(filter.value, filter.kind)
		if err != nil {
			return query, fmt.Errorf("%w: usage filter: %w", ErrInvalidArgument, err)
		}
		*filter.target = value
	}
	return query, nil
}

func usageLogFromRecord(row UsageLogRecord, tenant string) (UsageLog, error) {
	id, tenantID, err := encodeOwnedIDs(row.ID, IDJob, row.TenantID, tenant)
	if err != nil {
		return UsageLog{}, err
	}
	clientKeyID, err := EncodeID(row.ClientKeyID, IDClientKey)
	if err != nil {
		return UsageLog{}, err
	}
	requestID, err := EncodeID(row.RequestID, IDRequest)
	if err != nil {
		return UsageLog{}, err
	}
	return UsageLog{ID: id, TenantID: tenantID, ClientKeyID: clientKeyID,
		ClientKeyPrefix: row.ClientKeyPrefix, PublicModelID: row.PublicModelID, RequestID: requestID,
		ClientProtocol: row.ClientProtocol, MediaKind: row.MediaKind, Operation: row.Operation, IsStream: row.IsStream, Status: row.Status,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, TerminalAt: row.TerminalAt,
		ExpectedOutputs: row.ExpectedOutputs, ArtifactCount: row.ArtifactCount, DeliveredOutputs: row.DeliveredOutputs,
		ClientStatusCode: row.ClientStatusCode, UpstreamStatusCode: row.UpstreamStatusCode,
		InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, ResponseFormat: row.ResponseFormat, DeliveryMode: row.DeliveryMode,
		UpstreamDeliveryFormat: row.UpstreamDeliveryFormat, StorageProfileName: safeUsageText(row.StorageProfileName, 128),
		ChannelID: encodeOptionalOwnedID(row.ChannelID, IDChannel), ChannelName: row.ChannelName,
		ProviderProtocol: row.ProviderProtocol, UpstreamModelID: row.UpstreamModelID}, nil
}

func (catalog *Catalog) GetUsageLog(ctx context.Context, request UsageLogDetailRequest) (UsageLogDetail, error) {
	repository, ok := catalog.repository.(UsageLogRepository)
	if !ok {
		return UsageLogDetail{}, fmt.Errorf("usage log repository is not configured")
	}
	tenant, err := DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return UsageLogDetail{}, fmt.Errorf("%w: tenant_id: %w", ErrInvalidArgument, err)
	}
	id, err := DecodeID(request.JobID, IDJob)
	if err != nil {
		return UsageLogDetail{}, fmt.Errorf("%w: job_id: %w", ErrInvalidArgument, err)
	}
	row, err := repository.GetUsageLog(ctx, tenant, id)
	if err != nil {
		return UsageLogDetail{}, err
	}
	item, err := usageLogFromRecord(row.UsageLogRecord, tenant)
	if err != nil {
		return UsageLogDetail{}, err
	}
	if row.ID != id {
		return UsageLogDetail{}, fmt.Errorf("stored usage identity does not match requested job")
	}
	for i := range row.Attempts {
		attempt := &row.Attempts[i]
		attempt.ID, err = EncodeID(attempt.ID, IDAttempt)
		if err != nil {
			return UsageLogDetail{}, err
		}
		attempt.ChannelID, err = EncodeID(attempt.ChannelID, IDChannel)
		if err != nil {
			return UsageLogDetail{}, err
		}
		attempt.ProviderRequestID = safeUsageText(attempt.ProviderRequestID, 256)
		attempt.ErrorCode = safeUsageText(attempt.ErrorCode, 128)
		attempt.ErrorMessage = safeUsageText(attempt.ErrorMessage, 2048)
		attempt.FailureClass = safeUsageText(attempt.FailureClass, 64)
		attempt.RetryScope = safeUsageText(attempt.RetryScope, 64)
		attempt.ProviderLiability = safeUsageText(attempt.ProviderLiability, 32)
	}
	for i := range row.Exchanges {
		exchange := &row.Exchanges[i]
		exchange.RequestID = safeUsageText(exchange.RequestID, 128)
		exchange.Method = safeUsageText(exchange.Method, 16)
		exchange.Path = safeUsageText(exchange.Path, 2048)
		exchange.ContentType = safeUsageText(exchange.ContentType, 128)
		if len(exchange.Body) > 16384 {
			exchange.Body = ""
			exchange.BodyState = "too_large"
		} else if exchange.BodyState == "complete" && !json.Valid([]byte(exchange.Body)) {
			exchange.Body = ""
			exchange.BodyState = "invalid_json"
		}
		for name, value := range exchange.Headers {
			exchange.Headers[name] = safeUsageText(value, 512)
		}
	}
	for i := range row.ProviderExchanges {
		exchange := &row.ProviderExchanges[i]
		exchange.AttemptID, err = EncodeID(exchange.AttemptID, IDAttempt)
		if err != nil {
			return UsageLogDetail{}, err
		}
		exchange.RequestID = safeUsageText(exchange.RequestID, 128)
		exchange.Operation = safeUsageText(exchange.Operation, 32)
		exchange.Method = safeUsageText(exchange.Method, 16)
		exchange.Path = safeUsageText(exchange.Path, 2048)
		exchange.RequestContentType = safeUsageText(exchange.RequestContentType, 128)
		exchange.RequestBody = safeUsageText(exchange.RequestBody, 16384)
		exchange.RequestBodyState = safeUsageText(exchange.RequestBodyState, 32)
		exchange.ResponseContentType = safeUsageText(exchange.ResponseContentType, 128)
		if item.Status == "FAILED" && item.MediaKind == "image" {
			exchange.ResponseBody, exchange.ResponseBodyState = failedImageResponseBody(exchange.ResponseBody, exchange.ResponseBodyState)
		} else {
			exchange.ResponseBody = safeUsageText(exchange.ResponseBody, 16384)
		}
		exchange.ResponseBodyState = safeUsageText(exchange.ResponseBodyState, 32)
		for key, value := range exchange.RequestHeaders {
			exchange.RequestHeaders[key] = safeUsageText(value, 512)
		}
		for key, value := range exchange.ResponseHeaders {
			exchange.ResponseHeaders[key] = safeUsageText(value, 512)
		}
	}
	encodedArtifacts, err := encodeUsageArtifacts(row.Artifacts)
	if err != nil {
		return UsageLogDetail{}, err
	}
	if item.Status == "SUCCEEDED" && len(encodedArtifacts) == 0 {
		item.PreviewURLs = collectUsageDetailPreviewURLs(row.Exchanges, row.ProviderExchanges)
	}
	return UsageLogDetail{UsageLog: item, Prompt: row.Prompt, PromptTruncated: row.PromptTruncated,
		ErrorCode: safeUsageText(row.ErrorCode, 128), ErrorMessage: safeUsageText(row.ErrorMessage, 2048),
		Attempts: row.Attempts, Artifacts: encodedArtifacts, Exchanges: row.Exchanges, ProviderExchanges: row.ProviderExchanges, AttemptsTruncated: row.AttemptsTruncated, ArtifactsTruncated: row.ArtifactsTruncated,
		ImageRequest: projectUsageContract(row.ImageRequest, false), ImageResult: projectUsageContract(row.ImageResult, true)}, nil
}

// ExtractUsagePreviewURLs extracts up to 8 sanitized HTTP(S) image URLs from a
// recorded client or provider JSON response body.
func ExtractUsagePreviewURLs(body, bodyState string) []string {
	if bodyState != "complete" || strings.TrimSpace(body) == "" {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return nil
	}
	seen := make(map[string]struct{}, 8)
	urls := make([]string, 0, 4)
	add := func(raw any) {
		if len(urls) >= 8 {
			return
		}
		text, ok := raw.(string)
		if !ok {
			return
		}
		sanitized := strings.TrimSpace(httpcapture.SanitizeURL(text))
		if sanitized == "" || sanitized == "[redacted]" {
			return
		}
		lower := strings.ToLower(sanitized)
		if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
			return
		}
		if len(sanitized) > 2048 {
			return
		}
		if _, exists := seen[sanitized]; exists {
			return
		}
		seen[sanitized] = struct{}{}
		urls = append(urls, sanitized)
	}
	asObject := func(v any) map[string]any {
		m, _ := v.(map[string]any)
		return m
	}
	asSlice := func(v any) []any {
		s, _ := v.([]any)
		return s
	}
	for _, entry := range asSlice(root["data"]) {
		add(asObject(entry)["url"])
	}
	for _, entry := range asSlice(root["images"]) {
		if _, ok := entry.(string); ok {
			add(entry)
		} else {
			add(asObject(entry)["url"])
		}
	}
	for _, entry := range asSlice(root["image_urls"]) {
		add(entry)
	}
	for _, entry := range asSlice(asObject(root["output"])["results"]) {
		add(asObject(entry)["url"])
	}
	for _, candidate := range asSlice(root["candidates"]) {
		for _, part := range asSlice(asObject(asObject(candidate)["content"])["parts"]) {
			p := asObject(part)
			file := asObject(p["fileData"])
			if len(file) == 0 {
				file = asObject(p["file_data"])
			}
			mime, _ := file["mimeType"].(string)
			if mime == "" {
				mime, _ = file["mime_type"].(string)
			}
			if strings.HasPrefix(strings.ToLower(mime), "image/") {
				if uri, ok := file["fileUri"]; ok {
					add(uri)
				} else {
					add(file["file_uri"])
				}
			}
		}
	}
	return urls
}

func collectUsageDetailPreviewURLs(exchanges []UsageHTTPExchange, providerExchanges []UsageProviderHTTPExchange) []string {
	seen := make(map[string]struct{}, 8)
	urls := make([]string, 0, 4)
	appendAll := func(items []string) {
		for _, u := range items {
			if len(urls) >= 8 {
				return
			}
			if _, exists := seen[u]; !exists {
				seen[u] = struct{}{}
				urls = append(urls, u)
			}
		}
	}
	for i := len(exchanges) - 1; i >= 0; i-- {
		if exchanges[i].Status >= 200 && exchanges[i].Status < 300 {
			appendAll(ExtractUsagePreviewURLs(exchanges[i].Body, exchanges[i].BodyState))
		}
	}
	if len(urls) == 0 {
		for i := len(providerExchanges) - 1; i >= 0; i-- {
			ex := providerExchanges[i]
			if ex.Operation == "cancel" || ex.ResponseStatus == nil || *ex.ResponseStatus < 200 || *ex.ResponseStatus >= 300 {
				continue
			}
			appendAll(ExtractUsagePreviewURLs(ex.ResponseBody, ex.ResponseBodyState))
		}
	}
	return urls
}

var usageSensitiveText = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bdata:[^\s<>"']+`),
	regexp.MustCompile(`(?i)\bBearer\s+[^\s,;"']+`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|authorization|secret|password)["']?\s*[=:]\s*(?:"[^"]*"|'[^']*'|[^\[\s,;&}][^\s,;&}]*)`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]+`),
}

func safeUsageText(value string, limit int) string {
	value = httpcapture.SanitizeURLsInText(value)
	for _, pattern := range usageSensitiveText {
		value = pattern.ReplaceAllString(value, "[redacted]")
	}
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return value
}
