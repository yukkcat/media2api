package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// GetChannel reads one Channel using raw, tenant-scoped database identities.
func (repository *OperatorRepository) GetChannel(ctx context.Context, tenantID, channelID string) (controlplane.ChannelRecord, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.ChannelRecord{}, controlplane.ErrProviderConfigUnavailable
	}
	if tenantID == "" || channelID == "" {
		return controlplane.ChannelRecord{}, fmt.Errorf("%w: Tenant and Channel identities are required", controlplane.ErrInvalidArgument)
	}
	row, err := repository.queries.GetOperatorChannel(ctx, postgresdb.GetOperatorChannelParams{TenantID: tenantID, ID: channelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ChannelRecord{}, controlplane.ErrChannelNotFound
	}
	if err != nil {
		return controlplane.ChannelRecord{}, fmt.Errorf("get operator Channel: %w", err)
	}
	return decodeChannelRecordRow(row)
}
