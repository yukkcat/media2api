package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"
)

type modelStatisticsStoreStub struct {
	catalogRepositoryStub
	called bool
	ids    []string
	result []ModelStatistic
	err    error
}

func (stub *modelStatisticsStoreStub) ReadModelStatistics(_ context.Context, _ string, ids []string, from, to time.Time) ([]ModelStatistic, error) {
	stub.called = true
	stub.ids = append([]string(nil), ids...)
	if stub.err != nil {
		return nil, stub.err
	}
	result := append([]ModelStatistic(nil), stub.result...)
	for index := range result {
		if len(result[index].Buckets) != 0 {
			continue
		}
		layout := StatisticsBucketLayout(from, to)
		result[index].Buckets = make([]ModelStatisticBucket, layout.Count)
		for bucketIndex := range result[index].Buckets {
			start, end := layout.Bounds(bucketIndex)
			bucket := ModelStatisticBucket{From: start, To: end}
			if bucketIndex == 0 {
				bucket.Succeeded = result[index].Succeeded
				bucket.Failed = result[index].Failed
			}
			result[index].Buckets[bucketIndex] = bucket
		}
	}
	return result, nil
}

func TestCatalogModelStatisticsValidatesBatchAndEncodesIDs(t *testing.T) {
	const model = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	store := &modelStatisticsStoreStub{result: []ModelStatistic{{ModelID: model, Succeeded: 1}}}
	catalog, err := NewCatalog(store)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := catalog.GetModelStatistics(context.Background(), "ten_"+testTenantULID, []string{"pm_" + model}, StatisticsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !store.called || len(store.ids) != 1 || store.ids[0] != model {
		t.Fatalf("repository batch = %v, called=%v", store.ids, store.called)
	}
	if len(stats.Data) != 1 || stats.Data[0].ModelID != "pm_"+model || len(stats.Data[0].Buckets) != StatisticsBucketLayout(stats.From, stats.To).Count {
		t.Fatalf("statistics = %+v", stats)
	}
	if stats.To.Sub(stats.From) != 24*time.Hour {
		t.Fatalf("window = %s .. %s", stats.From, stats.To)
	}
}

func TestCatalogModelStatisticsRejectsInvalidBatchBeforeStore(t *testing.T) {
	store := &modelStatisticsStoreStub{}
	catalog, err := NewCatalog(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{nil, {"chn_" + testFirstResourceULID}, {"pm_" + testFirstResourceULID, "pm_" + testFirstResourceULID}} {
		if _, err = catalog.GetModelStatistics(context.Background(), "ten_"+testTenantULID, ids, StatisticsQuery{}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ids=%v error=%v", ids, err)
		}
	}
	if store.called {
		t.Fatal("repository was called for an invalid model batch")
	}
}

func TestCatalogModelStatisticsRejectsMissingAndInconsistentRows(t *testing.T) {
	const model = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	store := &modelStatisticsStoreStub{}
	catalog, err := NewCatalog(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = catalog.GetModelStatistics(context.Background(), "ten_"+testTenantULID, []string{"pm_" + model}, StatisticsQuery{}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("missing model error=%v", err)
	}
	store.result = []ModelStatistic{{ModelID: model, Succeeded: 1}}
	store.result[0].Buckets = make([]ModelStatisticBucket, 24)
	if _, err = catalog.GetModelStatistics(context.Background(), "ten_"+testTenantULID, []string{"pm_" + model}, StatisticsQuery{}); err == nil {
		t.Fatal("inconsistent bucket total accepted")
	}
}
