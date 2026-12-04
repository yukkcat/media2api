package operatorhttp

import (
	"context"
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

// SystemSettingsManager is the small control-plane seam required by the
// Settings page. Runtime credentials stay behind this boundary and are never
// represented by the generated response DTO.
type SystemSettingsManager interface {
	GetSystemSettings(context.Context) (controlplane.SystemSettingsRuntime, error)
	SaveSystemSettings(context.Context, controlplane.SystemSettingsUpdate) (controlplane.SystemSettingsRuntime, error)
}

// StorageProfileTester checks whether a saved profile can access its bucket.
// found is false when the profile ID is not configured.
type StorageProfileTester interface {
	TestStorageProfile(context.Context, string) (found bool, err error)
}

type StorageProfileTesterFunc func(context.Context, string) (bool, error)

func (fn StorageProfileTesterFunc) TestStorageProfile(ctx context.Context, id string) (bool, error) {
	return fn(ctx, id)
}

func systemSettingsDTO(value controlplane.SystemSettingsRuntime) generated.SystemSettings {
	created := value.CreatedAt
	proxyConfigured := value.OutboundProxyConfigured
	proxyDisplay := controlplane.ProxyURLForDisplay(value.OutboundProxyURL)
	profiles := make([]generated.StorageProfile, 0, len(value.StorageProfiles))
	for _, profile := range value.StorageProfiles {
		inUse := profile.InUse
		profiles = append(profiles, generated.StorageProfile{
			Id: profile.ID, Name: profile.Name, Provider: generated.StorageProfileProviderS3, Endpoint: profile.Endpoint,
			PublicEndpoint: profile.PublicEndpoint, Bucket: profile.Bucket, Region: profile.Region,
			Secure: profile.Secure, PathStyle: profile.PathStyle,
			AccessKeyConfigured: profile.AccessKeyConfigured, SecretKeyConfigured: profile.SecretKeyConfigured,
			InUse: &inUse,
		})
	}
	var defaultProfileID *string
	if value.DefaultStorageProfileID != "" {
		id := value.DefaultStorageProfileID
		defaultProfileID = &id
	}
	return generated.SystemSettings{
		OutputSaveMode: generated.SystemSettingsOutputSaveMode(value.OutputSaveMode), OutputRetentionHours: value.OutputRetentionHours,
		ConfigVersion:               value.ConfigVersion,
		StorageMode:                 generated.SystemSettingsStorageMode(value.StorageMode),
		DefaultStorageProfileId:     defaultProfileID,
		StorageProfiles:             profiles,
		ImagesEndpointProtocol:      generated.SystemSettingsImagesEndpointProtocol(value.ImagesEndpointProtocol),
		ResponseDeliveryPolicy:      generated.SystemSettingsResponseDeliveryPolicy(value.ResponseDeliveryPolicy),
		DefaultOutputFormat:         generated.SystemSettingsDefaultOutputFormat(value.DefaultOutputFormat),
		ImageCountMode:              generated.SystemSettingsImageCountMode(value.ImageCountMode),
		DefaultImageCount:           value.DefaultImageCount,
		MaxImageCount:               value.MaxImageCount,
		LocalCountLimit:             value.LocalCountLimit,
		LocalCountOverflowMode:      generated.SystemSettingsLocalCountOverflowMode(value.LocalCountOverflowMode),
		OutputFormatMode:            generated.SystemSettingsOutputFormatMode(value.OutputFormatMode),
		ResponseFormatMode:          generated.SystemSettingsResponseFormatMode(value.ResponseFormatMode),
		UploadTimeoutSeconds:        value.UploadTimeoutSeconds,
		UpstreamTimeoutSeconds:      value.UpstreamTimeoutSeconds,
		InputDownloadTimeoutSeconds: value.InputDownloadTimeoutSeconds,
		SyncWaitTimeoutSeconds:      value.SyncWaitTimeoutSeconds,
		ArtifactUrlTtlSeconds:       value.ArtifactURLTTLSeconds,
		LocalPublicEndpoint:         value.LocalPublicEndpoint,
		OutboundProxyConfigured:     &proxyConfigured,
		OutboundProxyDisplay:        &proxyDisplay,
		RetryEnabled:                value.RetryEnabled,
		RetryStatusCodes:            value.RetryStatusCodes,
		RetryMaxRetries:             value.RetryMaxRetries,
		RetryRoutePreference:        generated.SystemSettingsRetryRoutePreference(value.RetryRoutePreference),
		CooldownEnabled:             value.CooldownEnabled,
		CooldownStatusCodes:         value.CooldownStatusCodes,
		CooldownSeconds:             value.CooldownSeconds,
		CreatedAt:                   &created,
		UpdatedAt:                   value.UpdatedAt,
	}
}

func (adapter *Adapter) GetSystemSettings(ctx context.Context, _ generated.GetSystemSettingsRequestObject) (generated.GetSystemSettingsResponseObject, error) {
	if adapter.systemSettings == nil {
		return generated.GetSystemSettings503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_settings_unavailable", "系统设置暂不可用")}}, nil
	}
	value, err := adapter.systemSettings.GetSystemSettings(ctx)
	if err != nil {
		adapter.logger.Error("read system settings failed", "request_id", requestID(ctx), "error", err)
		return generated.GetSystemSettings500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "读取系统设置失败"))}, nil
	}
	return generated.GetSystemSettings200JSONResponse(systemSettingsDTO(value)), nil
}

func (adapter *Adapter) UpdateSystemSettings(ctx context.Context, request generated.UpdateSystemSettingsRequestObject) (generated.UpdateSystemSettingsResponseObject, error) {
	if adapter.systemSettings == nil {
		return generated.UpdateSystemSettings503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_settings_unavailable", "系统设置暂不可用")}}, nil
	}
	if request.Body == nil {
		return generated.UpdateSystemSettings400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "请求体不能为空"))}, nil
	}
	body := request.Body
	profileRequests := []generated.UpdateStorageProfile(nil)
	if body.StorageProfiles != nil {
		profileRequests = *body.StorageProfiles
	}
	profiles := make([]controlplane.StorageProfileUpdate, 0, len(profileRequests))
	for _, profile := range profileRequests {
		profiles = append(profiles, controlplane.StorageProfileUpdate{
			ID: profile.Id, Name: profile.Name, Provider: string(profile.Provider), Endpoint: profile.Endpoint,
			PublicEndpoint: profile.PublicEndpoint, Bucket: profile.Bucket, Region: profile.Region,
			Secure: profile.Secure, PathStyle: profile.PathStyle,
			AccessKey: profile.AccessKey, SecretKey: profile.SecretKey,
		})
	}
	var profilesPatch *[]controlplane.StorageProfileUpdate
	if body.StorageProfiles != nil {
		profilesPatch = &profiles
	}
	var defaultProfileID string
	if body.DefaultStorageProfileId != nil {
		defaultProfileID = *body.DefaultStorageProfileId
	}
	value, err := adapter.systemSettings.SaveSystemSettings(ctx, controlplane.SystemSettingsUpdate{
		OutputSaveMode: string(body.OutputSaveMode), OutputRetentionHours: body.OutputRetentionHours,
		ExpectedVersion:             body.ConfigVersion,
		StorageMode:                 string(body.StorageMode),
		DefaultStorageProfileID:     defaultProfileID,
		StorageProfiles:             profilesPatch,
		ImagesEndpointProtocol:      optionalEnumString(body.ImagesEndpointProtocol),
		ResponseDeliveryPolicy:      string(body.ResponseDeliveryPolicy),
		DefaultOutputFormat:         string(body.DefaultOutputFormat),
		ImageCountMode:              optionalEnumString(body.ImageCountMode),
		DefaultImageCount:           optionalInt(body.DefaultImageCount),
		MaxImageCount:               optionalInt(body.MaxImageCount),
		LocalCountLimit:             optionalInt(body.LocalCountLimit),
		LocalCountOverflowMode:      optionalEnumString(body.LocalCountOverflowMode),
		OutputFormatMode:            optionalEnumString(body.OutputFormatMode),
		ResponseFormatMode:          optionalEnumString(body.ResponseFormatMode),
		UploadTimeoutSeconds:        body.UploadTimeoutSeconds,
		UpstreamTimeoutSeconds:      optionalInt(body.UpstreamTimeoutSeconds),
		InputDownloadTimeoutSeconds: optionalInt(body.InputDownloadTimeoutSeconds),
		SyncWaitTimeoutSeconds:      optionalInt(body.SyncWaitTimeoutSeconds),
		ArtifactURLTTLSeconds:       body.ArtifactUrlTtlSeconds,
		LocalPublicEndpoint:         body.LocalPublicEndpoint,
		OutboundProxyURL:            body.OutboundProxyUrl,
		RetryEnabled:                body.RetryEnabled,
		RetryStatusCodes:            body.RetryStatusCodes,
		RetryMaxRetries:             body.RetryMaxRetries,
		RetryRoutePreference:        string(body.RetryRoutePreference),
		CooldownEnabled:             body.CooldownEnabled,
		CooldownStatusCodes:         body.CooldownStatusCodes,
		CooldownSeconds:             body.CooldownSeconds,
	})
	if errors.Is(err, controlplane.ErrInvalidArgument) {
		return generated.UpdateSystemSettings400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", err.Error()))}, nil
	}
	if errors.Is(err, controlplane.ErrSystemSettingsConflict) {
		return generated.UpdateSystemSettings409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "version_conflict", "系统设置已被修改，请刷新后再保存"))}, nil
	}
	if errors.Is(err, controlplane.ErrSystemSettingsUnavailable) {
		return generated.UpdateSystemSettings503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_settings_unavailable", "系统设置暂不可用")}}, nil
	}
	if err != nil {
		adapter.logger.Error("save system settings failed", "request_id", requestID(ctx), "error", err)
		return generated.UpdateSystemSettings500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "保存系统设置失败"))}, nil
	}
	return generated.UpdateSystemSettings200JSONResponse(systemSettingsDTO(value)), nil
}

func (adapter *Adapter) TestStorageProfile(ctx context.Context, request generated.TestStorageProfileRequestObject) (generated.TestStorageProfileResponseObject, error) {
	if adapter.storageProfileTester == nil {
		return generated.TestStorageProfile503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_settings_unavailable", "存储测试暂不可用")}}, nil
	}
	found, err := adapter.storageProfileTester.TestStorageProfile(ctx, request.ProfileId)
	if !found && err == nil {
		return generated.TestStorageProfile404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "storage_profile_not_found", "存储配置不存在"))}, nil
	}
	if err == nil {
		return generated.TestStorageProfile200JSONResponse{Message: "存储读写测试通过。"}, nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return generated.TestStorageProfile504JSONResponse(apiError(ctx, "storage_profile_timeout", "连接存储桶超时")), nil
	}
	if errors.Is(err, controlplane.ErrSystemSettingsUnavailable) {
		return generated.TestStorageProfile503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_settings_unavailable", "存储配置暂不可用")}}, nil
	}
	return generated.TestStorageProfile502JSONResponse(apiError(ctx, "storage_profile_unreachable", "无法访问存储桶，请检查端点、凭据和权限")), nil
}

func optionalEnumString[T ~string](value *T) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func optionalInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
