package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type overviewCatalogStub struct {
	catalogStub
	models   controlplane.Page[controlplane.PublicModel]
	channels controlplane.Page[controlplane.Channel]
	model    controlplane.ModelStatistics
	channel  controlplane.ChannelStatistics
	latency  controlplane.LatencyStatistics
	queryMu  sync.Mutex
	queries  []controlplane.StatisticsQuery
}

func (stub *overviewCatalogStub) ListPublicModels(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.PublicModel], error) {
	return stub.models, nil
}

func (stub *overviewCatalogStub) ListChannels(context.Context, controlplane.ScopedPageRequest) (controlplane.Page[controlplane.Channel], error) {
	return stub.channels, nil
}

func (stub *overviewCatalogStub) GetModelStatistics(_ context.Context, _ string, _ []string, query controlplane.StatisticsQuery) (controlplane.ModelStatistics, error) {
	stub.queryMu.Lock()
	defer stub.queryMu.Unlock()
	stub.queries = append(stub.queries, query)
	return stub.model, nil
}

func (stub *overviewCatalogStub) GetChannelStatistics(_ context.Context, _ string, _ []string, query controlplane.StatisticsQuery) (controlplane.ChannelStatistics, error) {
	stub.queryMu.Lock()
	defer stub.queryMu.Unlock()
	stub.queries = append(stub.queries, query)
	return stub.channel, nil
}

func (stub *overviewCatalogStub) GetLatencyStatistics(_ context.Context, _ string, query controlplane.StatisticsQuery) (controlplane.LatencyStatistics, error) {
	stub.queryMu.Lock()
	defer stub.queryMu.Unlock()
	stub.queries = append(stub.queries, query)
	return stub.latency, nil
}

type overviewRuntimeStub struct {
	runtimes map[string]ChannelRuntime
}

func (stub overviewRuntimeStub) ReadChannelRuntime(context.Context, string, string) (ChannelRuntime, error) {
	return ChannelRuntime{}, ErrChannelRuntimeUnavailable
}

func (stub overviewRuntimeStub) ReadChannelRuntimes(context.Context, string, []string) (map[string]ChannelRuntime, error) {
	return stub.runtimes, nil
}

func TestGetTenantOverviewUsesOneWindow(t *testing.T) {
	from := time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	modelID := "pm_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	channelID := "chn_01ARZ3NDEKTSV4RRFFQ69G5FAX"
	catalog := &overviewCatalogStub{
		models:   controlplane.Page[controlplane.PublicModel]{Data: []controlplane.PublicModel{{ID: modelID, PublicID: "image-pro", Status: "DISABLED"}}},
		channels: controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{{ID: channelID, Name: "主渠道", Protocol: "OPENAI", Status: "ACTIVE", ModelCount: pointerInt64(1), MaxRemoteOperations: 8}}},
		model: controlplane.ModelStatistics{From: from, To: to, Data: []controlplane.ModelStatistic{{
			ModelID: modelID, Succeeded: 3, Failed: 1, InFlight: 2, LatencySamples: 3, LatencyP50Ms: 200, LatencyP95Ms: 400,
			Buckets: []controlplane.ModelStatisticBucket{{From: from, To: to, Succeeded: 3, Failed: 1, LatencySamples: 3, LatencyP50Ms: 200, LatencyP95Ms: 400}},
		}}},
		channel: controlplane.ChannelStatistics{From: from, To: to, Data: []controlplane.ChannelStatistic{{
			ChannelID: channelID, Succeeded: 4, Failed: 1, LatencySamples: 4, LatencyP50Ms: 100, LatencyP95Ms: 300,
			Buckets: []controlplane.ChannelStatisticBucket{{From: from, To: to, Succeeded: 4, Failed: 1}},
		}}},
		latency: controlplane.LatencyStatistics{From: from, To: to, Completion: controlplane.CompletionLatencySummary{Samples: 3, AverageMs: 250, P50Ms: 200, P95Ms: 400}},
	}
	handler := newTestHandler(t, catalog, simulatorStub{}, Options{ChannelRuntime: overviewRuntimeStub{runtimes: map[string]ChannelRuntime{
		channelID: {InFlight: 2, Limit: 8, Available: 6, CapturedAt: to},
	}}})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/overview?from="+from.Format(time.RFC3339)+"&to="+to.Format(time.RFC3339), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		From             time.Time `json:"from"`
		To               time.Time `json:"to"`
		RuntimeAvailable bool      `json:"runtime_available"`
		Summary          struct {
			Succeeded   int64   `json:"succeeded"`
			Failed      int64   `json:"failed"`
			InFlight    int64   `json:"in_flight"`
			SuccessRate float64 `json:"success_rate"`
		} `json:"summary"`
		Channels []struct {
			Protocol            string `json:"protocol"`
			MaxRemoteOperations int    `json:"max_remote_operations"`
		} `json:"channels"`
		ModelStatistics   controlplane.ModelStatistics   `json:"model_statistics"`
		ChannelStatistics controlplane.ChannelStatistics `json:"channel_statistics"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.From.Equal(from) || !body.To.Equal(to) || !body.RuntimeAvailable {
		t.Fatalf("window/runtime = %+v", body)
	}
	if body.Summary.Succeeded != 3 || body.Summary.Failed != 1 || body.Summary.InFlight != 2 || body.Summary.SuccessRate != 0.75 {
		t.Fatalf("summary = %+v", body.Summary)
	}
	if len(body.Channels) != 1 || body.Channels[0].Protocol != "OPENAI" || body.Channels[0].MaxRemoteOperations != 8 {
		t.Fatalf("channel contract = %+v", body.Channels)
	}
	if len(body.ModelStatistics.Data) != 1 || len(body.ModelStatistics.Data[0].Buckets) != 1 || body.ModelStatistics.Data[0].Buckets[0].Succeeded != 3 {
		t.Fatalf("model statistics projection = %+v", body.ModelStatistics)
	}
	if len(body.ChannelStatistics.Data) != 1 || len(body.ChannelStatistics.Data[0].Buckets) != 1 || body.ChannelStatistics.Data[0].Buckets[0].Succeeded != 4 {
		t.Fatalf("channel statistics projection = %+v", body.ChannelStatistics)
	}
	if len(catalog.queries) != 3 {
		t.Fatalf("statistics query count = %d", len(catalog.queries))
	}
	for _, query := range catalog.queries {
		if query.From == nil || query.To == nil || !query.From.Equal(from) || !query.To.Equal(to) {
			t.Fatalf("statistics query window = %+v", query)
		}
	}
}

func pointerInt64(value int64) *int64 { return &value }
