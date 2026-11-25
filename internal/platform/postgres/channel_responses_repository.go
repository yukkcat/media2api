package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) GetChannelResponseRules(ctx context.Context, tenant, channel string) (controlplane.ChannelResponseRules, error) {
	return readChannelResponseRules(ctx, repository.queries, tenant, channel)
}
func readChannelResponseRules(ctx context.Context, q *postgresdb.Queries, tenant, channel string) (controlplane.ChannelResponseRules, error) {
	row, err := q.GetChannelResponseRules(ctx, postgresdb.GetChannelResponseRulesParams{TenantID: tenant, ChannelID: channel})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ChannelResponseRules{}, controlplane.ErrChannelNotFound
	}
	if err != nil {
		return controlplane.ChannelResponseRules{}, err
	}
	result := controlplane.ChannelResponseRules{Version: row.ConfigVersion}
	if err = json.Unmarshal(row.ResponseRules, &result.Rules); err != nil {
		return result, err
	}
	return result, result.Rules.Validate()
}
func (repository *OperatorRepository) SaveChannelResponseRules(ctx context.Context, request controlplane.ChannelResponseRulesUpdate) (controlplane.ChannelResponseRules, error) {
	if err := request.Rules.Validate(); err != nil {
		return controlplane.ChannelResponseRules{}, err
	}
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, q *postgresdb.Queries) (controlplane.ChannelResponseRules, error) {
		_, err := q.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.ChannelResponseRules{}, controlplane.ErrChannelNotFound
		}
		if err != nil {
			return controlplane.ChannelResponseRules{}, err
		}
		current, err := readChannelResponseRules(ctx, q, request.TenantID, request.ChannelID)
		if err != nil {
			return current, err
		}
		if current.Version != request.ExpectedVersion || current.Version == math.MaxInt64 {
			return current, controlplane.ErrChannelVersionConflict
		}
		if current.Rules == request.Rules {
			return current, nil
		}
		raw, err := json.Marshal(request.Rules)
		if err != nil {
			return current, err
		}
		err = q.UpdateChannelResponseRules(ctx, postgresdb.UpdateChannelResponseRulesParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ResponseRules: raw})
		if err != nil {
			return current, err
		}
		return controlplane.ChannelResponseRules{Version: current.Version + 1, Rules: request.Rules}, nil
	})
}
func (repository *OperatorRepository) ReadChannelStatistics(ctx context.Context, tenant string, ids []string, from, to time.Time) ([]controlplane.ChannelStatistic, error) {
	layout := controlplane.StatisticsBucketLayout(from, to)
	rows, err := repository.queries.GetChannelStatistics(ctx, postgresdb.GetChannelStatisticsParams{TenantID: tenant, ChannelIds: ids, FromTime: timestamptz(from), ToTime: timestamptz(to), BucketOrigin: timestamptz(layout.Origin), BucketSeconds: int32(layout.Width / time.Second), BucketCount: int32(layout.Count)})
	if err != nil {
		return nil, err
	}
	result := make([]controlplane.ChannelStatistic, 0, len(ids))
	for _, row := range rows {
		if len(result) == 0 || result[len(result)-1].ChannelID != row.ID {
			result = append(result, controlplane.ChannelStatistic{ChannelID: row.ID, Buckets: make([]controlplane.ChannelStatisticBucket, 0, layout.Count)})
		}
		stat := &result[len(result)-1]
		if stat.LatencySamples == 0 {
			stat.LatencySamples = row.LatencySamples
			stat.LatencyP50Ms = row.LatencyP50Ms
			stat.LatencyP95Ms = row.LatencyP95Ms
		}
		start, end := layout.Bounds(int(row.BucketIndex))
		stat.Succeeded += row.Succeeded
		stat.Failed += row.Failed
		stat.Buckets = append(stat.Buckets, controlplane.ChannelStatisticBucket{From: start, To: end, Succeeded: row.Succeeded, Failed: row.Failed})
	}
	return result, nil
}
