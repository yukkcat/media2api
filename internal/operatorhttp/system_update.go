package operatorhttp

import (
	"context"
	"errors"
	"time"

	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/selfupdate"
	"github.com/yukkcat/media2api/internal/updatecheck"
)

// SystemUpdateStatusManager is the read-only seam used by the Settings page.
// Implementations must not install, replace, or restart the running service.
type SystemUpdateStatusManager interface {
	Check(context.Context, bool) updatecheck.Result
}

type SystemUpdateManager interface {
	Status() selfupdate.State
	Start(string) (selfupdate.State, error)
}

func systemUpdateTaskDTO(state selfupdate.State) generated.SystemUpdateTask {
	return generated.SystemUpdateTask{Supported: state.Supported, Phase: generated.SystemUpdateTaskPhase(state.Phase), CurrentVersion: state.CurrentVersion, TargetVersion: state.TargetVersion, ErrorCode: state.ErrorCode, UpdatedAt: state.UpdatedAt}
}

func (adapter *Adapter) GetSystemUpdateTask(ctx context.Context, _ generated.GetSystemUpdateTaskRequestObject) (generated.GetSystemUpdateTaskResponseObject, error) {
	if adapter.systemUpdate == nil {
		return generated.GetSystemUpdateTask503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_update_unavailable", "系统更新暂不可用")}}, nil
	}
	return generated.GetSystemUpdateTask200JSONResponse(systemUpdateTaskDTO(adapter.systemUpdate.Status())), nil
}

func (adapter *Adapter) StartSystemUpdate(ctx context.Context, request generated.StartSystemUpdateRequestObject) (generated.StartSystemUpdateResponseObject, error) {
	if adapter.systemUpdate == nil {
		return generated.StartSystemUpdate503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_update_unavailable", "系统更新暂不可用")}}, nil
	}
	if request.Body == nil {
		return generated.StartSystemUpdate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "请选择要安装的新版本"))}, nil
	}
	state, err := adapter.systemUpdate.Start(request.Body.TargetVersion)
	switch {
	case err == nil:
		return generated.StartSystemUpdate202JSONResponse(systemUpdateTaskDTO(state)), nil
	case errors.Is(err, selfupdate.ErrBusy):
		return generated.StartSystemUpdate409JSONResponse{ConflictJSONResponse: generated.ConflictJSONResponse(apiError(ctx, "update_in_progress", "已有更新正在进行，请等待完成"))}, nil
	case errors.Is(err, selfupdate.ErrInvalidTarget):
		return generated.StartSystemUpdate400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_update_target", "请选择比当前版本更新的发布版本"))}, nil
	default:
		return generated.StartSystemUpdate503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_update_unavailable", "当前部署无法执行在线更新，请查看更新状态")}}, nil
	}
}

func systemUpdateStatusDTO(value updatecheck.Result) generated.SystemUpdateStatus {
	status := generated.CHECKFAILED
	switch value.Status {
	case "up_to_date":
		status = generated.CURRENT
	case "update_available":
		status = generated.UPDATEAVAILABLE
	case "development":
		status = generated.DEVELOPMENT
	case "invalid_current_version":
		status = generated.DEVELOPMENT
	}
	var publishedAt *time.Time
	if parsed, err := time.Parse(time.RFC3339, value.PublishedAt); err == nil {
		parsed = parsed.UTC()
		publishedAt = &parsed
	}
	var currentPublishedAt *time.Time
	if parsed, err := time.Parse(time.RFC3339, value.CurrentPublishedAt); err == nil {
		parsed = parsed.UTC()
		currentPublishedAt = &parsed
	}
	return generated.SystemUpdateStatus{
		CurrentVersion:     value.Current,
		LatestVersion:      value.Latest,
		UpdateAvailable:    value.UpdateAvailable,
		ReleaseUrl:         value.ReleaseURL,
		ReleaseNotes:       value.ReleaseNotes,
		PublishedAt:        publishedAt,
		CurrentPublishedAt: currentPublishedAt,
		Status:             status,
	}
}

func (adapter *Adapter) GetSystemUpdateStatus(ctx context.Context, request generated.GetSystemUpdateStatusRequestObject) (generated.GetSystemUpdateStatusResponseObject, error) {
	if adapter.systemUpdateStatus == nil {
		return generated.GetSystemUpdateStatus503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "system_update_unavailable", "系统更新检查暂不可用")}}, nil
	}
	force := request.Params.Force != nil && *request.Params.Force
	result := adapter.systemUpdateStatus.Check(ctx, force)
	return generated.GetSystemUpdateStatus200JSONResponse(systemUpdateStatusDTO(result)), nil
}
