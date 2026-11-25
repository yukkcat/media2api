package postgres

import (
	"context"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) ReadModelStatistics(ctx context.Context, tenant string, ids []string, from, to time.Time) ([]controlplane.ModelStatistic, error) {
	layout := controlplane.StatisticsBucketLayout(from, to)
	rows, err := repository.queries.GetModelStatistics(ctx, postgresdb.GetModelStatisticsParams{
		TenantID: tenant, ModelIds: ids, FromTime: timestamptz(from), ToTime: timestamptz(to),
		BucketOrigin: timestamptz(layout.Origin), BucketSeconds: int32(layout.Width / time.Second), BucketCount: int32(layout.Count),
	})
	if err != nil {
		return nil, err
	}
	result := make([]controlplane.ModelStatistic, 0, len(ids))
	for _, row := range rows {
		if len(result) == 0 || result[len(result)-1].ModelID != row.ID {
			result = append(result, controlplane.ModelStatistic{ModelID: row.ID, InFlight: row.InFlight, Buckets: make([]controlplane.ModelStatisticBucket, 0, layout.Count)})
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
		stat.Buckets = append(stat.Buckets, controlplane.ModelStatisticBucket{
			From: start, To: end, Succeeded: row.Succeeded, Failed: row.Failed,
			LatencySamples: row.HourlyLatencySamples, LatencyP50Ms: row.HourlyLatencyP50Ms, LatencyP95Ms: row.HourlyLatencyP95Ms,
		})
	}
	return result, nil
}

func (repository *OperatorRepository) ReadLatencyStatistics(ctx context.Context, tenant string, from, to time.Time) (controlplane.CompletionLatencySummary, []controlplane.LatencyBucket, error) {
	layout := controlplane.StatisticsBucketLayout(from, to)
	rows, err := repository.queries.GetLatencyStatistics(ctx, postgresdb.GetLatencyStatisticsParams{TenantID: tenant, FromTime: timestamptz(from), ToTime: timestamptz(to), BucketOrigin: timestamptz(layout.Origin), BucketSeconds: int32(layout.Width / time.Second), BucketCount: int32(layout.Count)})
	if err != nil {
		return controlplane.CompletionLatencySummary{}, nil, err
	}
	result := make([]controlplane.LatencyBucket, 0, len(rows))
	var summary controlplane.CompletionLatencySummary
	if len(rows) > 0 {
		summary = controlplane.CompletionLatencySummary{Samples: rows[0].SummarySamples, AverageMs: rows[0].SummaryAverageMs, P50Ms: rows[0].SummaryP50Ms, P95Ms: rows[0].SummaryP95Ms}
	}
	for _, row := range rows {
		start, end := layout.Bounds(int(row.BucketIndex))
		result = append(result, controlplane.LatencyBucket{From: start, To: end, Samples: row.Samples, P50Ms: row.P50Ms, P95Ms: row.P95Ms})
	}
	return summary, result, nil
}
