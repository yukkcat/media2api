package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type usageLogHider interface {
	HideUsageLogs(context.Context, controlplane.UsageLogHideRequest) (int, error)
}

type usageArtifactDeleter interface {
	DeleteUsageArtifacts(context.Context, controlplane.UsageArtifactDeleteRequest) (int, error)
}

func (adapter *Adapter) DeleteUsageArtifacts(ctx context.Context, request generated.DeleteUsageArtifactsRequestObject) (generated.DeleteUsageArtifactsResponseObject, error) {
	if adapter.usageLogs == nil {
		return generated.DeleteUsageArtifacts503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_artifacts_unavailable", "Usage image actions are temporarily unavailable")}}, nil
	}
	if request.Body == nil || len(request.Body.Artifacts) == 0 {
		return generated.DeleteUsageArtifacts400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "artifacts is required"))}, nil
	}
	deleter, ok := adapter.usageLogs.(usageArtifactDeleter)
	if !ok {
		return generated.DeleteUsageArtifacts503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_artifacts_unavailable", "Usage image actions are temporarily unavailable")}}, nil
	}
	items := make([]controlplane.UsageArtifactIdentity, 0, len(request.Body.Artifacts))
	for _, item := range request.Body.Artifacts {
		items = append(items, controlplane.UsageArtifactIdentity{JobID: item.JobId, ArtifactID: item.ArtifactId})
	}
	queued, err := deleter.DeleteUsageArtifacts(ctx, controlplane.UsageArtifactDeleteRequest{TenantID: string(request.TenantId), Artifacts: items})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.DeleteUsageArtifacts400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		if errors.Is(err, controlplane.ErrUsageArtifactConflict) {
			return generated.DeleteUsageArtifacts409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "artifact_conflict", "One or more selected images are no longer available for deletion"))}, nil
		}
		adapter.logger.Error("Operator Usage Artifact delete failed", "request_id", requestID(ctx), "error", err)
		return generated.DeleteUsageArtifacts500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.DeleteUsageArtifacts200JSONResponse{Removed: queued}, nil
}

func (adapter *Adapter) HideUsageLogs(ctx context.Context, request generated.HideUsageLogsRequestObject) (generated.HideUsageLogsResponseObject, error) {
	if adapter.usageLogs == nil {
		return generated.HideUsageLogs503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_logs_unavailable", "Usage logs are temporarily unavailable")}}, nil
	}
	if request.Body == nil || len(request.Body.JobIds) == 0 {
		return generated.HideUsageLogs400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "job_ids is required"))}, nil
	}
	hider, ok := adapter.usageLogs.(usageLogHider)
	if !ok {
		return generated.HideUsageLogs503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_logs_unavailable", "Usage log actions are temporarily unavailable")}}, nil
	}
	hidden, err := hider.HideUsageLogs(ctx, controlplane.UsageLogHideRequest{TenantID: string(request.TenantId), JobIDs: request.Body.JobIds})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.HideUsageLogs400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		adapter.logger.Error("Operator Usage Log hide failed", "request_id", requestID(ctx), "error", err)
		return generated.HideUsageLogs500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	return generated.HideUsageLogs200JSONResponse{Hidden: hidden}, nil
}

func (adapter *Adapter) GetUsageLog(ctx context.Context, request generated.GetUsageLogRequestObject) (generated.GetUsageLogResponseObject, error) {
	if adapter.usageLogs == nil {
		return generated.GetUsageLog503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_logs_unavailable", "Usage logs are temporarily unavailable")}}, nil
	}
	item, err := adapter.usageLogs.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: request.TenantId, JobID: request.JobId})
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidArgument) {
			return generated.GetUsageLog400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
		}
		if errors.Is(err, controlplane.ErrUsageLogNotFound) {
			return generated.GetUsageLog404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Usage log not found"))}, nil
		}
		adapter.logger.Error("Operator Usage Log detail failed", "request_id", requestID(ctx), "error", err)
		return generated.GetUsageLog500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	result := generated.UsageLogDetail{Job: toUsageLogPage(controlplane.Page[controlplane.UsageLog]{Data: []controlplane.UsageLog{item.UsageLog}}).Data[0],
		Prompt: item.Prompt, PromptTruncated: item.PromptTruncated, AttemptsTruncated: item.AttemptsTruncated, ArtifactsTruncated: item.ArtifactsTruncated,
		ImageRequest: toUsageContractDocument(item.ImageRequest), ImageResult: toUsageContractDocument(item.ImageResult),
		ErrorCode: optionalString(item.ErrorCode), ErrorMessage: optionalString(item.ErrorMessage),
		Attempts: make([]generated.UsageAttempt, 0, len(item.Attempts)), Artifacts: make([]generated.UsageArtifact, 0, len(item.Artifacts))}
	if len(item.Exchanges) > 0 {
		exchanges := make([]generated.UsageHTTPExchange, 0, len(item.Exchanges))
		for _, exchange := range item.Exchanges {
			requestBodyState := exchange.RequestBodyState
			if requestBodyState == "" {
				requestBodyState = "not_recorded"
			}
			requestHeaders := exchange.RequestHeaders
			if requestHeaders == nil {
				requestHeaders = map[string]string{}
			}
			exchanges = append(exchanges, generated.UsageHTTPExchange{
				RequestId: exchange.RequestID, Method: exchange.Method, Path: exchange.Path, Status: exchange.Status,
				RequestContentType: exchange.RequestContentType, RequestHeaders: requestHeaders,
				RequestBody: exchange.RequestBody, RequestBodyState: generated.UsageHTTPExchangeRequestBodyState(requestBodyState),
				ContentType: exchange.ContentType, Headers: exchange.Headers, Body: exchange.Body,
				BodyState: generated.UsageHTTPExchangeBodyState(exchange.BodyState), CreatedAt: exchange.CreatedAt,
			})
		}
		result.Exchanges = &exchanges
	}
	if len(item.ProviderExchanges) > 0 {
		exchanges := make([]generated.UsageProviderHTTPExchange, 0, len(item.ProviderExchanges))
		for _, exchange := range item.ProviderExchanges {
			var responseStatus *int
			if exchange.ResponseStatus != nil {
				value := *exchange.ResponseStatus
				responseStatus = &value
			}
			exchanges = append(exchanges, generated.UsageProviderHTTPExchange{
				RequestId: exchange.RequestID, AttemptId: exchange.AttemptID,
				Operation: generated.UsageProviderHTTPExchangeOperation(exchange.Operation),
				Method:    exchange.Method, Path: exchange.Path,
				RequestContentType: exchange.RequestContentType, RequestHeaders: exchange.RequestHeaders,
				RequestBody: exchange.RequestBody, RequestBodyState: generated.UsageProviderHTTPExchangeRequestBodyState(exchange.RequestBodyState),
				ResponseStatus: responseStatus, ResponseContentType: exchange.ResponseContentType,
				ResponseHeaders: exchange.ResponseHeaders, ResponseBody: exchange.ResponseBody,
				ResponseBodyState: generated.UsageProviderHTTPExchangeResponseBodyState(exchange.ResponseBodyState),
				CreatedAt:         exchange.CreatedAt,
			})
		}
		result.ProviderExchanges = &exchanges
	}
	for _, attempt := range item.Attempts {
		var upstreamStatus *int
		if attempt.UpstreamStatus >= 100 && attempt.UpstreamStatus <= 599 {
			upstreamStatus = &attempt.UpstreamStatus
		}
		var failureClass *generated.UsageAttemptFailureClass
		if attempt.FailureClass != "" {
			value := generated.UsageAttemptFailureClass(attempt.FailureClass)
			failureClass = &value
		}
		var retryScope *generated.UsageAttemptRetryScope
		if attempt.RetryScope != "" {
			value := generated.UsageAttemptRetryScope(attempt.RetryScope)
			retryScope = &value
		}
		var providerLiability *generated.UsageAttemptProviderLiability
		if attempt.ProviderLiability != "" {
			value := generated.UsageAttemptProviderLiability(attempt.ProviderLiability)
			providerLiability = &value
		}
		result.Attempts = append(result.Attempts, generated.UsageAttempt{Id: attempt.ID, Sequence: attempt.Sequence, ChannelId: attempt.ChannelID, ChannelName: attempt.ChannelName,
			Protocol: attempt.Protocol, UpstreamModelId: attempt.UpstreamModelID, Status: attempt.Status, ProviderRequestId: optionalString(attempt.ProviderRequestID),
			ErrorCode: optionalString(attempt.ErrorCode), ErrorMessage: optionalString(attempt.ErrorMessage), UpstreamStatus: upstreamStatus,
			FailureClass: failureClass, RetryScope: retryScope, ProviderLiability: providerLiability,
			CreatedAt: attempt.CreatedAt, SubmittedAt: attempt.SubmittedAt, TerminalAt: attempt.TerminalAt})
	}
	result.Artifacts = toUsageArtifacts(item.Artifacts)
	return generated.GetUsageLog200JSONResponse(result), nil
}

func toUsageContractDocument(value *controlplane.UsageContractDocument) *generated.UsageContractDocument {
	if value == nil {
		return nil
	}
	return &generated.UsageContractDocument{Body: value.Body, Truncated: value.Truncated}
}
