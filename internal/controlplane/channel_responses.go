package controlplane

import (
	"context"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
)

type ChannelResponseRules struct {
	Version int64                  `json:"version"`
	Rules   provider.ResponseRules `json:"rules"`
}
type ChannelResponseRulesUpdate struct {
	TenantID, ChannelID string
	ExpectedVersion     int64
	Rules               provider.ResponseRules
}
type ChannelResponseRulesStore interface {
	GetChannelResponseRules(context.Context, string, string) (ChannelResponseRules, error)
	SaveChannelResponseRules(context.Context, ChannelResponseRulesUpdate) (ChannelResponseRules, error)
}

func (manager *ProviderConfigManager) GetChannelResponseRules(ctx context.Context, tenant, channel string) (ChannelResponseRules, error) {
	tenant, channel, err := normalizeProviderStatusIDs(tenant, channel)
	if err != nil {
		return ChannelResponseRules{}, err
	}
	s, ok := manager.store.(ChannelResponseRulesStore)
	if !ok {
		return ChannelResponseRules{}, ErrProviderConfigUnavailable
	}
	return s.GetChannelResponseRules(ctx, tenant, channel)
}
func (manager *ProviderConfigManager) SaveChannelResponseRules(ctx context.Context, r ChannelResponseRulesUpdate) (ChannelResponseRules, error) {
	var err error
	r.TenantID, r.ChannelID, err = normalizeProviderStatusIDs(r.TenantID, r.ChannelID)
	if err != nil {
		return ChannelResponseRules{}, err
	}
	if r.ExpectedVersion < 1 {
		return ChannelResponseRules{}, fmt.Errorf("%w: invalid rule version", ErrInvalidArgument)
	}
	if err = r.Rules.Validate(); err != nil {
		return ChannelResponseRules{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	s, ok := manager.store.(ChannelResponseRulesStore)
	if !ok {
		return ChannelResponseRules{}, ErrProviderConfigUnavailable
	}
	return s.SaveChannelResponseRules(ctx, r)
}

type ChannelStatistic struct {
	ChannelID      string                   `json:"channel_id"`
	Succeeded      int64                    `json:"succeeded"`
	Failed         int64                    `json:"failed"`
	LatencySamples int64                    `json:"latency_samples"`
	LatencyP50Ms   int64                    `json:"latency_p50_ms"`
	LatencyP95Ms   int64                    `json:"latency_p95_ms"`
	Buckets        []ChannelStatisticBucket `json:"buckets"`
}
type ChannelStatisticBucket struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Succeeded int64     `json:"succeeded"`
	Failed    int64     `json:"failed"`
}
type ChannelStatistics struct {
	From time.Time          `json:"from"`
	To   time.Time          `json:"to"`
	Data []ChannelStatistic `json:"data"`
}
type ChannelStatisticsStore interface {
	ReadChannelStatistics(context.Context, string, []string, time.Time, time.Time) ([]ChannelStatistic, error)
}

func (catalog *Catalog) GetChannelStatistics(ctx context.Context, tenant string, ids []string, query StatisticsQuery) (ChannelStatistics, error) {
	tenant, err := DecodeID(tenant, IDTenant)
	if err != nil {
		return ChannelStatistics{}, fmt.Errorf("%w: tenant_id", ErrInvalidArgument)
	}
	if len(ids) < 1 || len(ids) > 100 {
		return ChannelStatistics{}, fmt.Errorf("%w: select 1–100 channels", ErrInvalidArgument)
	}
	decoded := make([]string, len(ids))
	seen := map[string]bool{}
	for i, id := range ids {
		decoded[i], err = DecodeID(id, IDChannel)
		if err != nil || seen[id] {
			return ChannelStatistics{}, fmt.Errorf("%w: invalid or duplicate channel_id", ErrInvalidArgument)
		}
		seen[id] = true
	}
	s, ok := catalog.repository.(ChannelStatisticsStore)
	if !ok {
		return ChannelStatistics{}, ErrProviderConfigUnavailable
	}
	// Read the attempt metadata index; no extra synchronous logging writes.
	from, to, err := query.window(time.Now())
	if err != nil {
		return ChannelStatistics{}, err
	}
	layout := StatisticsBucketLayout(from, to)
	data, err := s.ReadChannelStatistics(ctx, tenant, decoded, from, to)
	if err != nil {
		return ChannelStatistics{}, err
	}
	requested := make(map[string]struct{}, len(decoded))
	for _, id := range decoded {
		requested[id] = struct{}{}
	}
	seenData := make(map[string]struct{}, len(data))
	for i := range data {
		if _, ok := requested[data[i].ChannelID]; !ok {
			return ChannelStatistics{}, fmt.Errorf("Channel Statistics Store returned a channel outside the requested batch")
		}
		if _, ok := seenData[data[i].ChannelID]; ok || len(data[i].Buckets) != layout.Count {
			return ChannelStatistics{}, fmt.Errorf("Channel Statistics Store returned an incomplete series")
		}
		seenData[data[i].ChannelID] = struct{}{}
		var succeeded, failed int64
		for index, bucket := range data[i].Buckets {
			bucketFrom, bucketTo := layout.Bounds(index)
			if !bucket.From.Equal(bucketFrom) || !bucket.To.Equal(bucketTo) || bucket.Succeeded < 0 || bucket.Failed < 0 {
				return ChannelStatistics{}, fmt.Errorf("Channel Statistics Store returned an invalid bucket window")
			}
			succeeded += bucket.Succeeded
			failed += bucket.Failed
		}
		if succeeded != data[i].Succeeded || failed != data[i].Failed || data[i].LatencySamples < 0 || data[i].LatencyP50Ms < 0 || data[i].LatencyP95Ms < data[i].LatencyP50Ms || (data[i].LatencySamples == 0 && (data[i].LatencyP50Ms != 0 || data[i].LatencyP95Ms != 0)) {
			return ChannelStatistics{}, fmt.Errorf("Channel Statistics Store returned inconsistent totals")
		}
		data[i].ChannelID, err = EncodeID(data[i].ChannelID, IDChannel)
		if err != nil {
			return ChannelStatistics{}, err
		}
	}
	if len(seenData) != len(decoded) {
		return ChannelStatistics{}, fmt.Errorf("%w: one or more channels are unavailable in this tenant", ErrInvalidArgument)
	}
	return ChannelStatistics{From: from, To: to, Data: data}, nil
}
