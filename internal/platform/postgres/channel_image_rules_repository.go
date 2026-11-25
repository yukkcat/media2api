package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) GetChannelImageRules(ctx context.Context, tenantID, channelID string) (controlplane.ChannelImageRules, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.ChannelImageRules{}, controlplane.ErrProviderConfigUnavailable
	}
	return readChannelImageRules(ctx, repository.queries, tenantID, channelID)
}
func readChannelImageRules(ctx context.Context, queries *postgresdb.Queries, tenantID, channelID string) (controlplane.ChannelImageRules, error) {
	row, err := queries.GetChannelImageRules(ctx, postgresdb.GetChannelImageRulesParams{TenantID: tenantID, ChannelID: channelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ChannelImageRules{}, controlplane.ErrChannelNotFound
	}
	if err != nil {
		return controlplane.ChannelImageRules{}, err
	}
	result := controlplane.ChannelImageRules{Version: row.Version}
	if err = json.Unmarshal(row.Rules, &result.Rules); err != nil {
		return result, err
	}
	return result, media.ValidateImageRules(result.Rules)
}
func (repository *OperatorRepository) SaveChannelImageRules(ctx context.Context, request controlplane.ChannelImageRulesUpdate) (controlplane.ChannelImageRules, error) {
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, queries *postgresdb.Queries) (controlplane.ChannelImageRules, error) {
		_, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.ChannelImageRules{}, controlplane.ErrChannelNotFound
		}
		if err != nil {
			return controlplane.ChannelImageRules{}, err
		}
		current, err := readChannelImageRules(ctx, queries, request.TenantID, request.ChannelID)
		if err != nil {
			return current, err
		}
		if current.Version != request.ExpectedVersion || current.Version == math.MaxInt64 {
			return current, controlplane.ErrChannelVersionConflict
		}
		raw, err := json.Marshal(request.Rules)
		if err != nil {
			return current, err
		}
		old, _ := json.Marshal(current.Rules)
		var a, b any
		_ = json.Unmarshal(raw, &a)
		_ = json.Unmarshal(old, &b)
		normalized, _ := json.Marshal(a)
		previous, _ := json.Marshal(b)
		if string(normalized) == string(previous) {
			return current, nil
		}
		if err = queries.InsertChannelImageRules(ctx, postgresdb.InsertChannelImageRulesParams{TenantID: request.TenantID, ChannelID: request.ChannelID, Version: current.Version + 1, Rules: raw}); err != nil {
			return current, err
		}
		return controlplane.ChannelImageRules{Version: current.Version + 1, Rules: request.Rules}, nil
	})
}
