package controlplane

import (
	"context"
	"errors"
	"testing"
)

type channelModelsRepositoryStub func(context.Context, ListQuery) ([]ChannelModelRecord, error)

func (stub channelModelsRepositoryStub) ListChannelModels(ctx context.Context, query ListQuery) ([]ChannelModelRecord, error) {
	return stub(ctx, query)
}

func channelMappingFixture(id string) ChannelModelRecord {
	revision := testExtraResourceULID
	return ChannelModelRecord{
		Model:    PublicModelRecord{ID: id, TenantID: testTenantULID, ActiveRevisionID: &revision},
		Revision: ModelRevisionRecord{ID: revision, TenantID: testTenantULID, PublicModelID: id, Status: "PUBLISHED"},
		Route:    RouteRecord{TenantID: testTenantULID, ModelRevisionID: revision, ChannelID: testFirstResourceULID},
	}
}

func TestChannelModelsPageIsScopedAndBounded(t *testing.T) {
	catalog, _ := NewChannelModelsCatalog(channelModelsRepositoryStub(func(_ context.Context, query ListQuery) ([]ChannelModelRecord, error) {
		if query.TenantID != testTenantULID || query.ParentID != testFirstResourceULID || query.AfterID != testTenantULID || query.Limit != 2 {
			t.Fatalf("query = %+v", query)
		}
		return []ChannelModelRecord{channelMappingFixture(testFirstResourceULID), channelMappingFixture(testNextResourceULID)}, nil
	}))
	page, err := catalog.ListChannelModels(context.Background(), ChildPageRequest{TenantID: "ten_" + testTenantULID, ParentID: "chn_" + testFirstResourceULID, After: "pm_" + testTenantULID, Limit: 1})
	if err != nil || len(page.Data) != 1 || page.NextAfter != "pm_"+testFirstResourceULID {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestChannelModelsRejectsInvalidPageBeforeRepository(t *testing.T) {
	catalog, _ := NewChannelModelsCatalog(channelModelsRepositoryStub(func(context.Context, ListQuery) ([]ChannelModelRecord, error) {
		t.Fatal("repository reached")
		return nil, nil
	}))
	valid := ChildPageRequest{TenantID: "ten_" + testTenantULID, ParentID: "chn_" + testFirstResourceULID, Limit: 20}
	for _, mutate := range []func(*ChildPageRequest){func(r *ChildPageRequest) { r.TenantID = "bad" }, func(r *ChildPageRequest) { r.ParentID = "pm_" + testFirstResourceULID }, func(r *ChildPageRequest) { r.After = "chn_" + testFirstResourceULID }, func(r *ChildPageRequest) { r.Limit = MaxPageLimit + 1 }} {
		r := valid
		mutate(&r)
		if _, err := catalog.ListChannelModels(context.Background(), r); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("err=%v", err)
		}
	}
}

func TestChannelModelsRejectsLeakedOrStaleMappings(t *testing.T) {
	for name, mutate := range map[string]func(*ChannelModelRecord){
		"tenant":            func(r *ChannelModelRecord) { r.Revision.TenantID = testOtherTenantULID },
		"channel":           func(r *ChannelModelRecord) { r.Route.ChannelID = testNextResourceULID },
		"inactive revision": func(r *ChannelModelRecord) { r.Model.ActiveRevisionID = nil },
		"retired":           func(r *ChannelModelRecord) { r.Revision.Status = "RETIRED" },
		"wrong route":       func(r *ChannelModelRecord) { r.Route.ModelRevisionID = testNextResourceULID },
	} {
		t.Run(name, func(t *testing.T) {
			row := channelMappingFixture(testFirstResourceULID)
			mutate(&row)
			catalog, _ := NewChannelModelsCatalog(channelModelsRepositoryStub(func(context.Context, ListQuery) ([]ChannelModelRecord, error) { return []ChannelModelRecord{row}, nil }))
			if _, err := catalog.ListChannelModels(context.Background(), ChildPageRequest{TenantID: "ten_" + testTenantULID, ParentID: "chn_" + testFirstResourceULID}); err == nil {
				t.Fatal("accepted inconsistent mapping")
			}
		})
	}
}

func TestChannelModelsRejectsDuplicateCursorAndPropagatesMissingChannel(t *testing.T) {
	row := channelMappingFixture(testFirstResourceULID)
	catalog, _ := NewChannelModelsCatalog(channelModelsRepositoryStub(func(context.Context, ListQuery) ([]ChannelModelRecord, error) {
		return []ChannelModelRecord{row, row}, nil
	}))
	request := ChildPageRequest{TenantID: "ten_" + testTenantULID, ParentID: "chn_" + testFirstResourceULID}
	if _, err := catalog.ListChannelModels(context.Background(), request); err == nil {
		t.Fatal("accepted duplicate cursor")
	}
	catalog, _ = NewChannelModelsCatalog(channelModelsRepositoryStub(func(context.Context, ListQuery) ([]ChannelModelRecord, error) { return nil, ErrChannelNotFound }))
	if _, err := catalog.ListChannelModels(context.Background(), request); !errors.Is(err, ErrChannelNotFound) {
		t.Fatalf("err=%v", err)
	}
}
