package controlplane

import (
	"context"
	"fmt"
	"time"
)

// ModelStatistic is a tenant-scoped view of user-job health for one public
// model. Jobs are counted once; provider attempts and retries are not part of
// this view.
type ModelStatistic struct {
	ModelID        string                 `json:"model_id"`
	Succeeded      int64                  `json:"succeeded"`
	Failed         int64                  `json:"failed"`
	InFlight       int64                  `json:"in_flight"`
	LatencySamples int64                  `json:"latency_samples"`
	LatencyP50Ms   int64                  `json:"latency_p50_ms"`
	LatencyP95Ms   int64                  `json:"latency_p95_ms"`
	Buckets        []ModelStatisticBucket `json:"buckets"`
}

type ModelStatisticBucket struct {
	From           time.Time `json:"from"`
	To             time.Time `json:"to"`
	Succeeded      int64     `json:"succeeded"`
	Failed         int64     `json:"failed"`
	LatencySamples int64     `json:"latency_samples"`
	LatencyP50Ms   int64     `json:"latency_p50_ms"`
	LatencyP95Ms   int64     `json:"latency_p95_ms"`
}

type ModelStatistics struct {
	From time.Time        `json:"from"`
	To   time.Time        `json:"to"`
	Data []ModelStatistic `json:"data"`
}

type ModelStatisticsStore interface {
	ReadModelStatistics(context.Context, string, []string, time.Time, time.Time) ([]ModelStatistic, error)
}

func (catalog *Catalog) GetModelStatistics(ctx context.Context, tenant string, ids []string, query StatisticsQuery) (ModelStatistics, error) {
	tenant, err := DecodeID(tenant, IDTenant)
	if err != nil {
		return ModelStatistics{}, fmt.Errorf("%w: tenant_id", ErrInvalidArgument)
	}
	if len(ids) < 1 || len(ids) > MaxPageLimit {
		return ModelStatistics{}, fmt.Errorf("%w: select 1–100 models", ErrInvalidArgument)
	}
	decoded := make([]string, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for index, id := range ids {
		decoded[index], err = DecodeID(id, IDPublicModel)
		if err != nil {
			return ModelStatistics{}, fmt.Errorf("%w: invalid model_id", ErrInvalidArgument)
		}
		if _, exists := seen[decoded[index]]; exists {
			return ModelStatistics{}, fmt.Errorf("%w: duplicate model_id", ErrInvalidArgument)
		}
		seen[decoded[index]] = struct{}{}
	}
	store, ok := catalog.repository.(ModelStatisticsStore)
	if !ok {
		return ModelStatistics{}, ErrProviderConfigUnavailable
	}
	from, to, err := query.window(time.Now())
	if err != nil {
		return ModelStatistics{}, err
	}
	layout := StatisticsBucketLayout(from, to)
	data, err := store.ReadModelStatistics(ctx, tenant, decoded, from, to)
	if err != nil {
		return ModelStatistics{}, err
	}
	requested := make(map[string]struct{}, len(decoded))
	for _, id := range decoded {
		requested[id] = struct{}{}
	}
	seenData := make(map[string]struct{}, len(data))
	for index := range data {
		id := data[index].ModelID
		if _, ok := requested[id]; !ok {
			return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned a model outside the requested batch")
		}
		if _, ok := seenData[id]; ok {
			return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned a duplicate model")
		}
		seenData[id] = struct{}{}
		if len(data[index].Buckets) != layout.Count {
			return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned an incomplete series")
		}
		var succeeded, failed, latencySamples int64
		for bucketIndex, bucket := range data[index].Buckets {
			bucketFrom, bucketTo := layout.Bounds(bucketIndex)
			if !bucket.From.Equal(bucketFrom) || !bucket.To.Equal(bucketTo) {
				return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned an invalid bucket window")
			}
			succeeded += bucket.Succeeded
			failed += bucket.Failed
			latencySamples += bucket.LatencySamples
			if bucket.LatencySamples == 0 && (bucket.LatencyP50Ms != 0 || bucket.LatencyP95Ms != 0) {
				return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned an invalid latency bucket")
			}
			if bucket.LatencyP50Ms < 0 || bucket.LatencyP95Ms < bucket.LatencyP50Ms {
				return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned an invalid latency percentile")
			}
		}
		if succeeded != data[index].Succeeded || failed != data[index].Failed {
			return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned inconsistent totals")
		}
		if data[index].LatencySamples < 0 || latencySamples != data[index].LatencySamples || (data[index].LatencySamples == 0 && (data[index].LatencyP50Ms != 0 || data[index].LatencyP95Ms != 0)) || data[index].LatencyP50Ms < 0 || data[index].LatencyP95Ms < data[index].LatencyP50Ms {
			return ModelStatistics{}, fmt.Errorf("Model Statistics Store returned invalid latency statistics")
		}
		data[index].ModelID, err = EncodeID(data[index].ModelID, IDPublicModel)
		if err != nil {
			return ModelStatistics{}, err
		}
	}
	if len(seenData) != len(decoded) {
		return ModelStatistics{}, fmt.Errorf("%w: one or more models are unavailable in this tenant", ErrInvalidArgument)
	}
	return ModelStatistics{From: from, To: to, Data: data}, nil
}
