package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	"github.com/yukkcat/media2api/internal/scheduling"
)

type modelRuntimeProjectionStub struct {
	runtimePermitProjectionStub
	batches map[scheduling.PermitScope][][]string
	omit    bool
}

type modelRuntimeCatalogStub struct {
	records []controlplane.PublicModelRecord
	err     error
}

func (stub modelRuntimeCatalogStub) ListPublicModelsByIDs(context.Context, string, []string) ([]controlplane.PublicModelRecord, error) {
	return stub.records, stub.err
}

func (s *modelRuntimeProjectionStub) ReadPermitCounts(_ context.Context, _ string, scope scheduling.PermitScope, ids []string) (map[string]int, time.Time, error) {
	s.batches[scope] = append(s.batches[scope], append([]string(nil), ids...))
	counts := map[string]int{}
	if !s.omit {
		for _, id := range ids {
			counts[id] = 3
		}
	}
	return counts, time.Date(2026, 10, 9, 1, 0, 0, 0, time.UTC), s.err
}

func TestModelRuntimeBatchesModelsAndDeduplicatesAliases(t *testing.T) {
	channel := ulid.Make().String()
	entries := make([]controlplane.ModelRoutingRecord, 205)
	for i := range entries {
		entries[i] = controlplane.ModelRoutingRecord{Model: controlplane.PublicModelRecord{ID: ulid.Make().String()}, Routes: []controlplane.RouteRecord{{ChannelID: channel, UpstreamModelID: "image"}}}
	}
	stub := &modelRuntimeProjectionStub{batches: map[scheduling.PermitScope][][]string{}}
	reader := channelRuntimeReader{projections: stub, domain: "m2a:{img:000}"}
	result, err := reader.ReadModelRuntimes(context.Background(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Models) != 205 || len(result.ChannelModels) != 1 || result.ChannelModels[operatorhttp.ChannelModelRuntimeKey(channel, "image")] != 3 {
		t.Fatalf("counts: %+v", result)
	}
	if len(stub.batches[scheduling.PermitScopePublicModel]) != 3 || len(stub.batches[scheduling.PermitScopeChannelModel]) != 1 {
		t.Fatalf("batches: %v", stub.batches)
	}
	if stub.batches[scheduling.PermitScopeChannelModel][0][0] != scheduling.ChannelModelScopeID(channel, "image") {
		t.Fatal("model telemetry must read the same raw channel identity as execution")
	}
	for _, batches := range stub.batches {
		for _, batch := range batches {
			if len(batch) > 100 {
				t.Fatalf("unbounded batch: %d", len(batch))
			}
		}
	}
	stub.omit = true
	if _, err := reader.ReadModelRuntimes(context.Background(), entries); !errors.Is(err, operatorhttp.ErrChannelRuntimeUnavailable) {
		t.Fatalf("missing must not be zero: %v", err)
	}
	stub.omit = false
	stub.err = scheduling.ErrSchedulerEpochNotReady
	if _, err := reader.ReadModelRuntimes(context.Background(), entries); err == nil {
		t.Fatal("unready telemetry accepted")
	}
}

func TestModelRuntimeByIDsReadsPublicModelProjection(t *testing.T) {
	rawFirst := ulid.Make().String()
	rawSecond := ulid.Make().String()
	first, err := controlplane.EncodeID(rawFirst, controlplane.IDPublicModel)
	if err != nil {
		t.Fatal(err)
	}
	second, err := controlplane.EncodeID(rawSecond, controlplane.IDPublicModel)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := controlplane.EncodeID(ulid.Make().String(), controlplane.IDTenant)
	if err != nil {
		t.Fatal(err)
	}
	rawTenant, err := controlplane.DecodeID(tenant, controlplane.IDTenant)
	if err != nil {
		t.Fatal(err)
	}
	captured := time.Date(2026, time.October, 9, 1, 0, 0, 0, time.UTC)
	stub := &modelRuntimeProjectionStub{batches: map[scheduling.PermitScope][][]string{}, runtimePermitProjectionStub: runtimePermitProjectionStub{captured: captured}}
	reader := channelRuntimeReader{
		models:      modelRuntimeCatalogStub{records: []controlplane.PublicModelRecord{{ID: rawFirst, TenantID: rawTenant}, {ID: rawSecond, TenantID: rawTenant}}},
		projections: stub,
		domain:      "m2a:{img:000}",
	}
	counts, gotAt, err := reader.ReadModelRuntimesByIDs(context.Background(), tenant, []string{second, first})
	if err != nil {
		t.Fatal(err)
	}
	if counts[first] != 3 || counts[second] != 3 || !gotAt.Equal(captured) {
		t.Fatalf("counts = %v captured_at = %v", counts, gotAt)
	}
	if got := stub.batches[scheduling.PermitScopePublicModel]; len(got) != 1 || len(got[0]) != 2 || got[0][0] != rawSecond || got[0][1] != rawFirst {
		t.Fatalf("projection request = %v", got)
	}
}

func TestModelRuntimeByIDsRejectsMissingOrForeignModels(t *testing.T) {
	t.Parallel()

	rawModel := ulid.Make().String()
	modelID, err := controlplane.EncodeID(rawModel, controlplane.IDPublicModel)
	if err != nil {
		t.Fatal(err)
	}
	rawTenant := ulid.Make().String()
	tenantID, err := controlplane.EncodeID(rawTenant, controlplane.IDTenant)
	if err != nil {
		t.Fatal(err)
	}
	projection := &modelRuntimeProjectionStub{batches: map[scheduling.PermitScope][][]string{}}
	for name, records := range map[string][]controlplane.PublicModelRecord{
		"missing": nil,
		"foreign": {{ID: rawModel, TenantID: ulid.Make().String()}},
	} {
		t.Run(name, func(t *testing.T) {
			reader := channelRuntimeReader{
				models:      modelRuntimeCatalogStub{records: records},
				projections: projection,
				domain:      "m2a:{img:000}",
			}
			if _, _, err := reader.ReadModelRuntimesByIDs(context.Background(), tenantID, []string{modelID}); !errors.Is(err, controlplane.ErrPublicModelNotFound) {
				t.Fatalf("error = %v, want ErrPublicModelNotFound", err)
			}
		})
	}
}
