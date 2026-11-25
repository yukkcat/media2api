package postgres

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// GetChannels reads only the tenant-scoped configuration needed by runtime telemetry.
func (repository *OperatorRepository) GetChannels(ctx context.Context, tenantID string, channelIDs []string) ([]controlplane.ChannelRecord, error) {
	if repository == nil || repository.queries == nil {
		return nil, controlplane.ErrProviderConfigUnavailable
	}
	if err := validateRawULID("Tenant ID", tenantID); err != nil {
		return nil, fmt.Errorf("%w: %w", controlplane.ErrInvalidArgument, err)
	}
	if len(channelIDs) < 1 || len(channelIDs) > 100 {
		return nil, fmt.Errorf("%w: runtime reads require between 1 and 100 Channel IDs", controlplane.ErrInvalidArgument)
	}
	unique := make(map[string]struct{}, len(channelIDs))
	for _, channelID := range channelIDs {
		if err := validateRawULID("Channel ID", channelID); err != nil {
			return nil, fmt.Errorf("%w: %w", controlplane.ErrInvalidArgument, err)
		}
		if _, duplicate := unique[channelID]; duplicate {
			return nil, fmt.Errorf("%w: runtime reads require unique Channel IDs", controlplane.ErrInvalidArgument)
		}
		unique[channelID] = struct{}{}
	}
	rows, err := repository.queries.GetOperatorChannelRuntimeConfigs(ctx, postgresdb.GetOperatorChannelRuntimeConfigsParams{
		TenantID: tenantID, ChannelIds: channelIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("get operator Channel runtime configurations: %w", err)
	}
	channels := make([]controlplane.ChannelRecord, len(rows))
	for index, row := range rows {
		channels[index] = controlplane.ChannelRecord{
			ID: row.ID, TenantID: row.TenantID, MaxRemoteOperations: int(row.MaxRemoteOperations),
		}
	}
	return channels, nil
}
