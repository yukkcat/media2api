package operatorhttp

import (
	"context"
	"time"

	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/updatecheck"
)

// SystemUpdateStatusManager is the read-only seam used by the Settings page.
// Implementations must not install, replace, or restart the running service.
type SystemUpdateStatusManager interface {
	Check(context.Context, bool) updatecheck.Result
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
	return generated.SystemUpdateStatus{
		CurrentVersion:  value.Current,
		LatestVersion:   value.Latest,
		UpdateAvailable: value.UpdateAvailable,
		ReleaseUrl:      value.ReleaseURL,
		ReleaseNotes:    value.ReleaseNotes,
		PublishedAt:     publishedAt,
		Status:          status,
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
