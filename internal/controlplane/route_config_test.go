package controlplane

import (
	"context"
	"errors"
	"testing"
)

const (
	testRouteTenantRaw   = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testRouteRevisionRaw = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	testRouteChannelRaw  = "01ARZ3NDEKTSV4RRFFQ69G5FB1"
)

type routeConfigStoreStub struct {
	request RouteCreate
	result  RouteRecord
	err     error
	calls   int
}

func (stub *routeConfigStoreStub) CreateRoute(_ context.Context, request RouteCreate) (RouteRecord, error) {
	stub.calls++
	stub.request = request
	if stub.err != nil {
		return RouteRecord{}, stub.err
	}
	return stub.result, nil
}

func validRouteCreate() RouteCreate {
	return RouteCreate{
		TenantID: testRouteTenantRaw, ModelRevisionID: testRouteRevisionRaw, ChannelID: testRouteChannelRaw,
		Priority: 2, Weight: 3, UpstreamModelID: "gpt-image-1", AdapterRevision: "openai-images/v1",
	}
}

func TestRouteConfigManagerNormalizesAndPersistsRoute(t *testing.T) {
	t.Parallel()
	store := &routeConfigStoreStub{result: RouteRecord{TenantID: testRouteTenantRaw, ModelRevisionID: testRouteRevisionRaw, ChannelID: testRouteChannelRaw}}
	manager, err := NewRouteConfigManager(store)
	if err != nil {
		t.Fatal(err)
	}
	request := validRouteCreate()
	request.UpstreamModelID = " gpt-image-1 "
	request.AdapterRevision = " openai-images/v1 "
	if _, err := manager.CreateRoute(context.Background(), request); err != nil {
		t.Fatalf("CreateRoute() error = %v", err)
	}
	if store.calls != 1 || store.request.Status != "ACTIVE" || store.request.UpstreamModelID != "gpt-image-1" || store.request.AdapterRevision != "openai-images/v1" {
		t.Fatalf("stored Route = %+v calls=%d", store.request, store.calls)
	}
}

func TestRouteConfigManagerRejectsInvalidBeforeStore(t *testing.T) {
	t.Parallel()
	store := &routeConfigStoreStub{}
	manager, err := NewRouteConfigManager(store)
	if err != nil {
		t.Fatal(err)
	}
	cases := []RouteCreate{
		{TenantID: testRouteTenantRaw, ModelRevisionID: testRouteRevisionRaw, ChannelID: testRouteChannelRaw, Weight: 1, UpstreamModelID: "model", AdapterRevision: "adapter", Status: "PAUSED"},
		func() RouteCreate { value := validRouteCreate(); value.Weight = 0; return value }(),
		func() RouteCreate { value := validRouteCreate(); value.UpstreamModelID = ""; return value }(),
	}
	for _, request := range cases {
		if _, err := manager.CreateRoute(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("request %+v error = %v, want ErrInvalidArgument", request, err)
		}
	}
	if store.calls != 0 {
		t.Fatalf("invalid requests reached store: %d", store.calls)
	}
}

func TestRouteConfigManagerPropagatesStoreErrors(t *testing.T) {
	t.Parallel()
	store := &routeConfigStoreStub{err: ErrRouteConflict}
	manager, err := NewRouteConfigManager(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreateRoute(context.Background(), validRouteCreate()); !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("CreateRoute() error = %v", err)
	}
}

var _ RouteConfigStore = (*routeConfigStoreStub)(nil)
