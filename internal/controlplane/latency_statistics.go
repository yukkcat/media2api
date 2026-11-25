package controlplane

import (
	"context"
	"fmt"
	"time"
)

// LatencyBucket contains exact percentiles over successful upstream attempts
// completed inside one bucket. Percentiles from separate buckets are not additive.
type LatencyBucket struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Samples int64     `json:"samples"`
	P50Ms   int64     `json:"p50_ms"`
	P95Ms   int64     `json:"p95_ms"`
}

type LatencyStatistics struct {
	From       time.Time                `json:"from"`
	To         time.Time                `json:"to"`
	Completion CompletionLatencySummary `json:"completion"`
	Data       []LatencyBucket          `json:"data"`
}

// CompletionLatencySummary measures successful Jobs from creation to completion,
// including queueing, retries and artifact storage. Each Job contributes once.
// Full-window percentiles cannot be combined from hourly percentiles and have
// a different sample population from the upstream Attempt buckets.
type CompletionLatencySummary struct {
	Samples   int64 `json:"samples"`
	AverageMs int64 `json:"average_ms"`
	P50Ms     int64 `json:"p50_ms"`
	P95Ms     int64 `json:"p95_ms"`
}

type LatencyStatisticsStore interface {
	ReadLatencyStatistics(context.Context, string, time.Time, time.Time) (CompletionLatencySummary, []LatencyBucket, error)
}

func (catalog *Catalog) GetLatencyStatistics(ctx context.Context, tenant string, query StatisticsQuery) (LatencyStatistics, error) {
	tenant, err := DecodeID(tenant, IDTenant)
	if err != nil {
		return LatencyStatistics{}, fmt.Errorf("%w: tenant_id", ErrInvalidArgument)
	}
	store, ok := catalog.repository.(LatencyStatisticsStore)
	if !ok {
		return LatencyStatistics{}, ErrProviderConfigUnavailable
	}
	from, to, err := query.window(time.Now())
	if err != nil {
		return LatencyStatistics{}, err
	}
	layout := StatisticsBucketLayout(from, to)
	summary, buckets, err := store.ReadLatencyStatistics(ctx, tenant, from, to)
	if err != nil {
		return LatencyStatistics{}, err
	}
	if len(buckets) != layout.Count {
		return LatencyStatistics{}, fmt.Errorf("Latency Statistics Store returned an incomplete series")
	}
	if summary.Samples < 0 || summary.AverageMs < 0 || summary.P50Ms < 0 || summary.P95Ms < summary.P50Ms || (summary.Samples == 0 && (summary.AverageMs != 0 || summary.P50Ms != 0 || summary.P95Ms != 0)) {
		return LatencyStatistics{}, fmt.Errorf("Latency Statistics Store returned an invalid completion summary")
	}
	for index, bucket := range buckets {
		start, end := layout.Bounds(index)
		if !bucket.From.Equal(start) || !bucket.To.Equal(end) || bucket.Samples < 0 || bucket.P50Ms < 0 || bucket.P95Ms < bucket.P50Ms || (bucket.Samples == 0 && (bucket.P50Ms != 0 || bucket.P95Ms != 0)) {
			return LatencyStatistics{}, fmt.Errorf("Latency Statistics Store returned an invalid percentile bucket")
		}
	}
	return LatencyStatistics{From: from, To: to, Completion: summary, Data: buckets}, nil
}
