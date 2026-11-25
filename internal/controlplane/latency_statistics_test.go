package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"
)

type latencyStatisticsStoreStub struct {
	catalogRepositoryStub
	summary CompletionLatencySummary
	mutate  func([]LatencyBucket) []LatencyBucket
	err     error
}

func (s *latencyStatisticsStoreStub) ReadLatencyStatistics(_ context.Context, _ string, from, to time.Time) (CompletionLatencySummary, []LatencyBucket, error) {
	layout := StatisticsBucketLayout(from, to)
	buckets := make([]LatencyBucket, layout.Count)
	for i := range buckets {
		start, end := layout.Bounds(i)
		buckets[i] = LatencyBucket{From: start, To: end}
	}
	if s.mutate != nil {
		buckets = s.mutate(buckets)
	}
	return s.summary, buckets, s.err
}

func TestCatalogLatencyStatisticsSeparatesJobsAndAttempts(t *testing.T) {
	store := &latencyStatisticsStoreStub{
		summary: CompletionLatencySummary{Samples: 1, AverageMs: 1000, P50Ms: 1000, P95Ms: 1000},
		mutate: func(buckets []LatencyBucket) []LatencyBucket {
			buckets[23].Samples, buckets[23].P50Ms, buckets[23].P95Ms = 3, 100, 200
			return buckets
		},
	}
	catalog, err := NewCatalog(store)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := catalog.GetLatencyStatistics(context.Background(), "ten_"+testTenantULID, StatisticsQuery{})
	if err != nil || stats.Completion != store.summary || len(stats.Data) != StatisticsBucketLayout(stats.From, stats.To).Count || stats.To.Sub(stats.From) != 24*time.Hour {
		t.Fatalf("statistics=%+v, error=%v", stats, err)
	}
	store.summary = CompletionLatencySummary{}
	if _, err := catalog.GetLatencyStatistics(context.Background(), "ten_"+testTenantULID, StatisticsQuery{}); err != nil {
		t.Fatalf("upstream success before Job completion: %v", err)
	}
}

func TestCatalogLatencyStatisticsRejectsInvalidData(t *testing.T) {
	store := &latencyStatisticsStoreStub{}
	catalog, err := NewCatalog(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range []CompletionLatencySummary{
		{Samples: -1}, {AverageMs: 1}, {Samples: 1, AverageMs: -1}, {P50Ms: 1, P95Ms: 2}, {Samples: 1, P50Ms: 2, P95Ms: 1}, {Samples: 1, P50Ms: -1},
	} {
		store.summary = summary
		if _, err := catalog.GetLatencyStatistics(context.Background(), "ten_"+testTenantULID, StatisticsQuery{}); err == nil {
			t.Fatalf("accepted invalid completion summary %+v", summary)
		}
	}
	store.summary = CompletionLatencySummary{}
	store.mutate = func(buckets []LatencyBucket) []LatencyBucket { return buckets[1:] }
	if _, err := catalog.GetLatencyStatistics(context.Background(), "ten_"+testTenantULID, StatisticsQuery{}); err == nil {
		t.Fatal("accepted incomplete buckets")
	}
	store.err = errors.New("database unavailable")
	if _, err := catalog.GetLatencyStatistics(context.Background(), "ten_"+testTenantULID, StatisticsQuery{}); !errors.Is(err, store.err) {
		t.Fatalf("store error=%v", err)
	}
}
