package operatorhttp

import (
	"errors"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func classifyProviderStatusFailure(err error) providerConfigFailure {
	switch {
	case errors.Is(err, controlplane.ErrChannelVersionConflict), errors.Is(err, controlplane.ErrCredentialVersionConflict):
		return providerConfigFailure{status: 409, code: "configuration_version_conflict", message: "The Provider configuration version has changed; refresh its metadata before retrying"}
	case errors.Is(err, controlplane.ErrChannelNotFound), errors.Is(err, controlplane.ErrCredentialNotFound), errors.Is(err, controlplane.ErrTenantNotFound):
		return providerConfigFailure{status: 404, code: "configuration_not_found", message: "The requested Provider configuration was not found"}
	default:
		return classifyProviderConfigFailure(err)
	}
}
