package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const (
	runtimeTestTenant  = "ten_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	runtimeTestChannel = "chn_01ARZ3NDEKTSV4RRFFQ69G5FB2"
)

type runtimeChannelCatalogStub struct {
	record     controlplane.ChannelRecord
	err        error
	calls      int
	tenantID   string
	channelID  string
	records    []controlplane.ChannelRecord
	batchIDs   []string
	batchCalls int
}

func (stub *runtimeChannelCatalogStub) GetChannels(_ context.Context, tenantID string, channelIDs []string) ([]controlplane.ChannelRecord, error) {
	stub.batchCalls++
	stub.tenantID = tenantID
	stub.batchIDs = append([]string(nil), channelIDs...)
	return stub.records, stub.err
}

func (stub *runtimeChannelCatalogStub) GetChannel(_ context.Context, tenantID, channelID string) (controlplane.ChannelRecord, error) {
	stub.calls++
	stub.tenantID = tenantID
	stub.channelID = channelID
	return stub.record, stub.err
}

type runtimePermitProjectionStub struct {
	inFlight   int
	captured   time.Time
	err        error
	calls      int
	domain     string
	scope      scheduling.PermitScope
	scopeID    string
	counts     map[string]int
	batchIDs   []string
	batchCalls int
}

func (stub *runtimePermitProjectionStub) ReadPermitCounts(_ context.Context, domain string, scope scheduling.PermitScope, scopeIDs []string) (map[string]int, time.Time, error) {
	stub.batchCalls++
	stub.domain = domain
	stub.scope = scope
	stub.batchIDs = append([]string(nil), scopeIDs...)
	return stub.counts, stub.captured, stub.err
}

func (stub *runtimePermitProjectionStub) ReadPermitCount(_ context.Context, domain string, scope scheduling.PermitScope, scopeID string) (int, time.Time, error) {
	stub.calls++
	stub.domain = domain
	stub.scope = scope
	stub.scopeID = scopeID
	return stub.inFlight, stub.captured, stub.err
}

func runtimeChannelRecord() controlplane.ChannelRecord {
	return controlplane.ChannelRecord{
		ID:                  "01ARZ3NDEKTSV4RRFFQ69G5FB2",
		TenantID:            "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		MaxRemoteOperations: 8,
	}
}

func TestChannelRuntimeReaderUsesExactChannelLookup(t *testing.T) {
	t.Parallel()

	catalog := &runtimeChannelCatalogStub{record: runtimeChannelRecord()}
	captured := time.Date(2026, time.September, 30, 1, 2, 3, 0, time.UTC)
	projection := &runtimePermitProjectionStub{inFlight: 3, captured: captured}
	reader := channelRuntimeReader{channels: catalog, projections: projection, domain: "images"}

	runtime, err := reader.ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
	if err != nil {
		t.Fatalf("ReadChannelRuntime() error = %v", err)
	}
	if catalog.calls != 1 || catalog.tenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || catalog.channelID != "01ARZ3NDEKTSV4RRFFQ69G5FB2" {
		t.Fatalf("exact lookup = calls %d tenant %q channel %q", catalog.calls, catalog.tenantID, catalog.channelID)
	}
	if projection.calls != 1 || projection.domain != "images" || projection.scope != scheduling.PermitScopeChannel || projection.scopeID != "01ARZ3NDEKTSV4RRFFQ69G5FB2" {
		t.Fatalf("permit lookup = calls %d domain %q scope %q id %q", projection.calls, projection.domain, projection.scope, projection.scopeID)
	}
	if runtime.InFlight != 3 || runtime.Limit != 8 || runtime.Available != 5 || !runtime.CapturedAt.Equal(captured) {
		t.Fatalf("runtime = %+v", runtime)
	}
}

func TestChannelRuntimeReaderClampsAvailableAtZero(t *testing.T) {
	t.Parallel()

	projection := &runtimePermitProjectionStub{inFlight: 12}
	reader := channelRuntimeReader{channels: &runtimeChannelCatalogStub{record: runtimeChannelRecord()}, projections: projection, domain: "images"}
	runtime, err := reader.ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
	if err != nil {
		t.Fatalf("ReadChannelRuntime() error = %v", err)
	}
	if runtime.Available != 0 {
		t.Fatalf("available = %d, want 0", runtime.Available)
	}
}

func TestChannelRuntimeReaderRejectsCrossTenantRecord(t *testing.T) {
	t.Parallel()

	record := runtimeChannelRecord()
	record.TenantID = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	projection := &runtimePermitProjectionStub{}
	reader := channelRuntimeReader{channels: &runtimeChannelCatalogStub{record: record}, projections: projection, domain: "images"}
	_, err := reader.ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
	if !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("error = %v, want ErrChannelNotFound", err)
	}
	if projection.calls != 0 {
		t.Fatalf("projection calls = %d, want 0", projection.calls)
	}
}

func TestChannelRuntimeReaderPropagatesChannelErrors(t *testing.T) {
	t.Parallel()

	lookupErr := errors.New("database unavailable")
	reader := channelRuntimeReader{
		channels:    &runtimeChannelCatalogStub{err: lookupErr},
		projections: &runtimePermitProjectionStub{},
		domain:      "images",
	}
	_, err := reader.ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
	if !errors.Is(err, lookupErr) {
		t.Fatalf("error = %v, want lookup error", err)
	}
}

func TestChannelRuntimeReaderMapsProjectionReadinessToUnavailable(t *testing.T) {
	t.Parallel()

	for _, projectionErr := range []error{scheduling.ErrSchedulerEpochNotReady, context.Canceled, context.DeadlineExceeded} {
		projectionErr := projectionErr
		t.Run(projectionErr.Error(), func(t *testing.T) {
			t.Parallel()
			reader := channelRuntimeReader{
				channels:    &runtimeChannelCatalogStub{record: runtimeChannelRecord()},
				projections: &runtimePermitProjectionStub{err: projectionErr},
				domain:      "images",
			}
			_, err := reader.ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
			if !errors.Is(err, operatorhttp.ErrChannelRuntimeUnavailable) {
				t.Fatalf("error = %v, want ErrChannelRuntimeUnavailable", err)
			}
		})
	}
}

func TestChannelRuntimeReaderRejectsInvalidPublicIDs(t *testing.T) {
	t.Parallel()

	reader := channelRuntimeReader{channels: &runtimeChannelCatalogStub{record: runtimeChannelRecord()}, projections: &runtimePermitProjectionStub{}}
	for name, tenantID := range map[string]string{"tenant": "bad", "channel": runtimeTestTenant} {
		name, tenantID := name, tenantID
		t.Run(name, func(t *testing.T) {
			channelID := runtimeTestChannel
			if name == "channel" {
				channelID = "bad"
			}
			_, err := reader.ReadChannelRuntime(context.Background(), tenantID, channelID)
			if !errors.Is(err, controlplane.ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
}

func TestChannelRuntimeReaderWithoutDependenciesIsUnavailable(t *testing.T) {
	t.Parallel()

	_, err := (channelRuntimeReader{}).ReadChannelRuntime(context.Background(), runtimeTestTenant, runtimeTestChannel)
	if !errors.Is(err, operatorhttp.ErrChannelRuntimeUnavailable) {
		t.Fatalf("error = %v, want ErrChannelRuntimeUnavailable", err)
	}
}

func TestChannelRuntimeBatchReadsOnceAndJoinsByID(t *testing.T) {
	t.Parallel()
	first := runtimeChannelRecord()
	second := first
	second.ID = "01ARZ3NDEKTSV4RRFFQ69G5FB3"
	second.MaxRemoteOperations = 2
	captured := time.Now().UTC()
	catalog := &runtimeChannelCatalogStub{records: []controlplane.ChannelRecord{second, first}}
	projection := &runtimePermitProjectionStub{counts: map[string]int{first.ID: 0, second.ID: 3}, captured: captured}
	reader := channelRuntimeReader{channels: catalog, projections: projection, domain: "images"}
	ids := []string{runtimeTestChannel, "chn_" + second.ID}
	runtimes, err := reader.ReadChannelRuntimes(context.Background(), runtimeTestTenant, ids)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.calls != 0 || catalog.batchCalls != 1 || projection.calls != 0 || projection.batchCalls != 1 || catalog.tenantID != first.TenantID || projection.scope != scheduling.PermitScopeChannel || projection.domain != "images" {
		t.Fatalf("lookups: catalog = %+v projection = %+v", catalog, projection)
	}
	if !reflect.DeepEqual(catalog.batchIDs, []string{first.ID, second.ID}) || !reflect.DeepEqual(projection.batchIDs, catalog.batchIDs) {
		t.Fatalf("batch IDs = %v / %v", catalog.batchIDs, projection.batchIDs)
	}
	if len(runtimes) != 2 || runtimes[ids[0]].Available != 8 || runtimes[ids[1]].InFlight != 3 || runtimes[ids[1]].Limit != 2 || runtimes[ids[1]].Available != 0 || !runtimes[ids[0]].CapturedAt.Equal(captured) {
		t.Fatalf("snapshots = %+v", runtimes)
	}
}

func TestChannelRuntimeBatchValidatesBeforeReading(t *testing.T) {
	t.Parallel()
	for name, ids := range map[string][]string{
		"empty": nil, "duplicate": {runtimeTestChannel, runtimeTestChannel}, "invalid": {"bad"}, "oversized": make([]string, operatorhttp.MaxChannelRuntimeBatch+1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			catalog := &runtimeChannelCatalogStub{}
			projection := &runtimePermitProjectionStub{}
			_, err := (channelRuntimeReader{channels: catalog, projections: projection}).ReadChannelRuntimes(context.Background(), runtimeTestTenant, ids)
			if !errors.Is(err, controlplane.ErrInvalidArgument) || catalog.batchCalls != 0 || projection.batchCalls != 0 {
				t.Fatalf("err = %v reads = %d/%d", err, catalog.batchCalls, projection.batchCalls)
			}
		})
	}
}

func TestChannelRuntimeBatchRejectsIncompleteOrForeignCatalog(t *testing.T) {
	t.Parallel()
	foreign := runtimeChannelRecord()
	foreign.TenantID = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	unrequested := runtimeChannelRecord()
	unrequested.ID = "01ARZ3NDEKTSV4RRFFQ69G5FB3"
	for name, records := range map[string][]controlplane.ChannelRecord{"missing": nil, "foreign": {foreign}, "unrequested": {unrequested}, "duplicate": {runtimeChannelRecord(), runtimeChannelRecord()}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			projection := &runtimePermitProjectionStub{}
			reader := channelRuntimeReader{channels: &runtimeChannelCatalogStub{records: records}, projections: projection}
			ids := []string{runtimeTestChannel}
			if name == "duplicate" {
				ids = append(ids, "chn_01ARZ3NDEKTSV4RRFFQ69G5FB3")
			}
			_, err := reader.ReadChannelRuntimes(context.Background(), runtimeTestTenant, ids)
			if !errors.Is(err, controlplane.ErrChannelNotFound) || projection.batchCalls != 0 {
				t.Fatalf("err = %v projection reads = %d", err, projection.batchCalls)
			}
		})
	}
}

func TestChannelRuntimeBatchProjectionUnavailable(t *testing.T) {
	t.Parallel()
	for name, projection := range map[string]*runtimePermitProjectionStub{
		"not ready": {err: scheduling.ErrSchedulerEpochNotReady}, "timeout": {err: context.DeadlineExceeded}, "canceled": {err: context.Canceled}, "missing count": {counts: map[string]int{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := channelRuntimeReader{channels: &runtimeChannelCatalogStub{records: []controlplane.ChannelRecord{runtimeChannelRecord()}}, projections: projection}
			_, err := reader.ReadChannelRuntimes(context.Background(), runtimeTestTenant, []string{runtimeTestChannel})
			if !errors.Is(err, operatorhttp.ErrChannelRuntimeUnavailable) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
