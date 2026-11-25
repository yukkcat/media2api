package operatorhttp

import (
	"context"
	"errors"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type ModelDiscoveryManager interface {
	DiscoverModels(context.Context, controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryResult, error)
}

func (adapter *Adapter) DiscoverChannelModels(ctx context.Context, request generated.DiscoverChannelModelsRequestObject) (generated.DiscoverChannelModelsResponseObject, error) {
	if request.Body == nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	tenant, err := controlplane.DecodeID(request.TenantId, controlplane.IDTenant)
	if err != nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	channel, err := controlplane.DecodeID(request.ChannelId, controlplane.IDChannel)
	if err != nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	credential, err := controlplane.DecodeID(request.Body.CredentialId, controlplane.IDCredential)
	if err != nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrInvalidArgument), nil
	}
	if adapter.modelDiscovery == nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrModelDiscoveryUnavailable), nil
	}
	result, err := adapter.modelDiscovery.DiscoverModels(ctx, controlplane.ModelDiscoveryRequest{TenantID: tenant, ChannelID: channel, CredentialID: credential})
	if err != nil {
		return modelDiscoveryFailure(ctx, err), nil
	}
	credentialID, err := controlplane.EncodeID(result.CredentialID, controlplane.IDCredential)
	if err != nil {
		return modelDiscoveryFailure(ctx, controlplane.ErrModelDiscoveryUnavailable), nil
	}
	models := make([]generated.DiscoveredModel, 0, len(result.Models))
	for _, model := range result.Models {
		models = append(models, generated.DiscoveredModel{Id: model.ID, DisplayName: optionalString(model.DisplayName)})
	}
	return generated.DiscoverChannelModels200JSONResponse{
		Object: "list", Data: models, Protocol: generated.ModelDiscoveryResultProtocol(result.Protocol),
		CredentialId: credentialID, FetchedAt: result.FetchedAt, Truncated: result.Truncated,
	}, nil
}

func modelDiscoveryFailure(ctx context.Context, err error) generated.DiscoverChannelModelsResponseObject {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		return generated.DiscoverChannelModels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Saved Tenant, Channel and Credential IDs are required"))}
	case errors.Is(err, controlplane.ErrModelDiscoveryUnsupported):
		return generated.DiscoverChannelModels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "model_discovery_unsupported", "This protocol does not support model discovery; add the model manually"))}
	case errors.Is(err, controlplane.ErrModelDiscoveryTarget):
		return generated.DiscoverChannelModels400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "model_discovery_target_denied", "The saved upstream address is not allowed by the model discovery network policy"))}
	case errors.Is(err, controlplane.ErrCredentialNotFound), errors.Is(err, controlplane.ErrChannelNotFound):
		return generated.DiscoverChannelModels404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "parent_not_found", "The saved Channel or Credential was not found in this Tenant"))}
	case errors.Is(err, controlplane.ErrModelDiscoveryDisabled):
		return generated.DiscoverChannelModels409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "model_discovery_disabled", "Enable the Channel and Credential before discovering models"))}
	case errors.Is(err, controlplane.ErrModelDiscoveryUpstream):
		failure := describeModelDiscoveryFailure(err)
		return generated.DiscoverChannelModels502JSONResponse(apiError(ctx, "model_discovery_failed", failure.message))
	default:
		retryAfter := 1
		return generated.DiscoverChannelModels503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "operator_unavailable", "Model discovery is temporarily unavailable"), Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter}}}
	}
}

type modelDiscoveryFailureDescription struct {
	message string
}

func describeModelDiscoveryFailure(err error) modelDiscoveryFailureDescription {
	var failure *controlplane.ModelDiscoveryFailure
	if !errors.As(err, &failure) || failure == nil {
		return modelDiscoveryFailureDescription{message: "无法读取上游模型目录，请检查渠道地址和 Key，或直接填写模型 ID。"}
	}
	if failure.UpstreamStatus > 0 {
		switch {
		case failure.UpstreamStatus == 401 || failure.UpstreamStatus == 403:
			return modelDiscoveryFailureDescription{message: "上游拒绝认证（HTTP " + fmt.Sprint(failure.UpstreamStatus) + "），请检查渠道 Key。"}
		case failure.UpstreamStatus == 429:
			return modelDiscoveryFailureDescription{message: "上游限流（HTTP 429），请稍后重试。"}
		case failure.UpstreamStatus >= 500:
			return modelDiscoveryFailureDescription{message: "上游服务暂时不可用（HTTP " + fmt.Sprint(failure.UpstreamStatus) + "），请稍后重试。"}
		default:
			return modelDiscoveryFailureDescription{message: "上游返回 HTTP " + fmt.Sprint(failure.UpstreamStatus) + "，请检查渠道地址和认证配置。"}
		}
	}
	switch failure.Reason {
	case controlplane.ModelDiscoveryFailureFakeIP:
		return modelDiscoveryFailureDescription{message: "本机 DNS 返回了 Fake-IP 地址，当前请求未选中应用出站代理。请在 Media2API 系统设置中配置全局代理，或关闭本机 Fake-IP DNS 后重试。"}
	case controlplane.ModelDiscoveryFailureDNS:
		return modelDiscoveryFailureDescription{message: "无法解析上游地址（DNS），请检查域名和网络。"}
	case controlplane.ModelDiscoveryFailureConnection:
		return modelDiscoveryFailureDescription{message: "无法连接上游，请检查地址、端口或网络。"}
	case controlplane.ModelDiscoveryFailureTimeout:
		return modelDiscoveryFailureDescription{message: "上游响应超时，请检查网络或上游负载后重试。"}
	case controlplane.ModelDiscoveryFailureResponse:
		return modelDiscoveryFailureDescription{message: "读取上游响应失败，请稍后重试或检查上游稳定性。"}
	case controlplane.ModelDiscoveryFailureFormat:
		return modelDiscoveryFailureDescription{message: "上游返回的模型目录格式无法识别，请确认协议地址或直接填写模型 ID。"}
	default:
		return modelDiscoveryFailureDescription{message: "无法读取上游模型目录，请检查渠道地址和 Key，或直接填写模型 ID。"}
	}
}
