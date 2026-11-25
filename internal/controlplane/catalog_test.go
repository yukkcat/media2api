package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"
)

const (
	testTenantULID        = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testOtherTenantULID   = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	testFirstResourceULID = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	testNextResourceULID  = "01ARZ3NDEKTSV4RRFFQ69G5FAY"
	testExtraResourceULID = "01ARZ3NDEKTSV4RRFFQ69G5FAZ"
)

type catalogRepositoryStub struct {
	listTenants        func(context.Context, ListQuery) ([]TenantRecord, error)
	listClientKeys     func(context.Context, ListQuery) ([]ClientKeyRecord, error)
	listPublicModels   func(context.Context, ListQuery) ([]PublicModelRecord, error)
	listModelRevisions func(context.Context, ListQuery) ([]ModelRevisionRecord, error)
	listChannels       func(context.Context, ListQuery) ([]ChannelRecord, error)
	listCredentials    func(context.Context, ListQuery) ([]CredentialRecord, error)
	listRoutes         func(context.Context, ListQuery) ([]RouteRecord, error)
}

func (stub catalogRepositoryStub) ListTenants(ctx context.Context, query ListQuery) ([]TenantRecord, error) {
	if stub.listTenants == nil {
		return nil, nil
	}
	return stub.listTenants(ctx, query)
}

func (stub catalogRepositoryStub) ListClientKeys(ctx context.Context, query ListQuery) ([]ClientKeyRecord, error) {
	if stub.listClientKeys == nil {
		return nil, nil
	}
	return stub.listClientKeys(ctx, query)
}

func (stub catalogRepositoryStub) ListPublicModels(ctx context.Context, query ListQuery) ([]PublicModelRecord, error) {
	if stub.listPublicModels == nil {
		return nil, nil
	}
	return stub.listPublicModels(ctx, query)
}

func (stub catalogRepositoryStub) ListModelRevisions(ctx context.Context, query ListQuery) ([]ModelRevisionRecord, error) {
	if stub.listModelRevisions == nil {
		return nil, nil
	}
	return stub.listModelRevisions(ctx, query)
}

func (stub catalogRepositoryStub) ListChannels(ctx context.Context, query ListQuery) ([]ChannelRecord, error) {
	if stub.listChannels == nil {
		return nil, nil
	}
	return stub.listChannels(ctx, query)
}

func (stub catalogRepositoryStub) ListCredentials(ctx context.Context, query ListQuery) ([]CredentialRecord, error) {
	if stub.listCredentials == nil {
		return nil, nil
	}
	return stub.listCredentials(ctx, query)
}

func (stub catalogRepositoryStub) ListRoutes(ctx context.Context, query ListQuery) ([]RouteRecord, error) {
	if stub.listRoutes == nil {
		return nil, nil
	}
	return stub.listRoutes(ctx, query)
}

func TestCatalogUsesBoundedKeysetPagination(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0).UTC()
	repository := catalogRepositoryStub{listTenants: func(_ context.Context, query ListQuery) ([]TenantRecord, error) {
		if query.AfterID != testTenantULID || query.Limit != 3 {
			t.Fatalf("ListTenants query = %+v", query)
		}
		return []TenantRecord{
			{ID: testFirstResourceULID, Name: "one", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now},
			{ID: testNextResourceULID, Name: "two", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now},
			{ID: testExtraResourceULID, Name: "three", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now},
		}, nil
	}}
	catalog, err := NewCatalog(repository)
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListTenants(context.Background(), PageRequest{After: "ten_" + testTenantULID, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 2 || page.Data[0].ID != "ten_"+testFirstResourceULID || page.NextAfter != "ten_"+testNextResourceULID {
		t.Fatalf("page = %+v", page)
	}
}

func TestCatalogRejectsInvalidCursorBeforeRepository(t *testing.T) {
	t.Parallel()

	called := false
	catalog, err := NewCatalog(catalogRepositoryStub{listTenants: func(context.Context, ListQuery) ([]TenantRecord, error) {
		called = true
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = catalog.ListTenants(context.Background(), PageRequest{After: "chn_" + testTenantULID})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ListTenants error = %v", err)
	}
	if called {
		t.Fatal("Repository was called for an invalid cursor")
	}
}

func TestCatalogRejectsCrossTenantRepositoryData(t *testing.T) {
	t.Parallel()

	catalog, err := NewCatalog(catalogRepositoryStub{listChannels: func(context.Context, ListQuery) ([]ChannelRecord, error) {
		return []ChannelRecord{{ID: testFirstResourceULID, TenantID: testOtherTenantULID}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = catalog.ListChannels(context.Background(), ScopedPageRequest{TenantID: "ten_" + testTenantULID})
	if err == nil {
		t.Fatal("ListChannels accepted a cross-Tenant row")
	}
}

var _ CatalogRepository = catalogRepositoryStub{}

func TestChannelCatalogKeepsConfiguredModelTotals(t *testing.T) {
	t.Parallel()
	catalog, err := NewCatalog(catalogRepositoryStub{listChannels: func(context.Context, ListQuery) ([]ChannelRecord, error) {
		return []ChannelRecord{
			{ID: testFirstResourceULID, TenantID: testTenantULID, ModelCount: 47},
			{ID: testNextResourceULID, TenantID: testTenantULID, ModelCount: 0},
		}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListChannels(context.Background(), ScopedPageRequest{TenantID: "ten_" + testTenantULID, Limit: 20})
	if err != nil || len(page.Data) != 2 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	for index, want := range []int64{47, 0} {
		if got := page.Data[index].ModelCount; got == nil || *got != want {
			t.Fatalf("channel %d count=%v want=%d", index, got, want)
		}
	}
}
