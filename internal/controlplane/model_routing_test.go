package controlplane

import (
	"context"
	"errors"
	"testing"
)

type modelRoutingRepositoryStub func(context.Context, ListQuery) ([]ModelRoutingRecord, error)

func (stub modelRoutingRepositoryStub) ListModelRouting(ctx context.Context, query ListQuery) ([]ModelRoutingRecord, error) {
	return stub(ctx, query)
}

func modelRoutingFixture(modelID, revisionID string) ModelRoutingRecord {
	return ModelRoutingRecord{
		Model: PublicModelRecord{
			ID:               modelID,
			TenantID:         testTenantULID,
			PublicID:         "image-" + modelID,
			Status:           "ACTIVE",
			ActiveRevisionID: &revisionID,
		},
		Revision: &ModelRevisionRecord{
			ID:            revisionID,
			TenantID:      testTenantULID,
			PublicModelID: modelID,
			Revision:      1,
			Status:        "PUBLISHED",
		},
		Routes: []RouteRecord{{
			TenantID:        testTenantULID,
			ModelRevisionID: revisionID,
			ChannelID:       testFirstResourceULID,
			Priority:        0,
			Weight:          1,
			UpstreamModelID: "upstream-" + modelID,
			AdapterRevision: "adapter-v1",

			Status: "ACTIVE",
		}},
	}
}

func TestModelRoutingPageIsScopedAndBounded(t *testing.T) {
	first := modelRoutingFixture(testFirstResourceULID, testExtraResourceULID)
	second := modelRoutingFixture(testNextResourceULID, testTenantULID)
	catalog, err := NewModelRoutingCatalog(modelRoutingRepositoryStub(func(_ context.Context, query ListQuery) ([]ModelRoutingRecord, error) {
		if query.TenantID != testTenantULID || query.AfterID != testTenantULID || query.Limit != 2 {
			t.Fatalf("query = %+v", query)
		}
		return []ModelRoutingRecord{first, second}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListModelRouting(context.Background(), ScopedPageRequest{
		TenantID: "ten_" + testTenantULID,
		After:    "pm_" + testTenantULID,
		Limit:    1,
	})
	if err != nil || len(page.Data) != 1 || page.NextAfter != "pm_"+testFirstResourceULID {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestModelRoutingAllowsUnpublishedModelWithoutRevision(t *testing.T) {
	row := ModelRoutingRecord{Model: PublicModelRecord{ID: testFirstResourceULID, TenantID: testTenantULID, PublicID: "draft", Status: "ACTIVE"}}
	catalog, err := NewModelRoutingCatalog(modelRoutingRepositoryStub(func(context.Context, ListQuery) ([]ModelRoutingRecord, error) {
		return []ModelRoutingRecord{row}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.ListModelRouting(context.Background(), ScopedPageRequest{TenantID: "ten_" + testTenantULID}); err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestModelRoutingRejectsInconsistentRows(t *testing.T) {
	cases := map[string]func(*ModelRoutingRecord){
		"model tenant":            func(row *ModelRoutingRecord) { row.Model.TenantID = testOtherTenantULID },
		"revision tenant":         func(row *ModelRoutingRecord) { row.Revision.TenantID = testOtherTenantULID },
		"revision model":          func(row *ModelRoutingRecord) { row.Revision.PublicModelID = testNextResourceULID },
		"active revision":         func(row *ModelRoutingRecord) { row.Model.ActiveRevisionID = nil },
		"route tenant":            func(row *ModelRoutingRecord) { row.Routes[0].TenantID = testOtherTenantULID },
		"route revision":          func(row *ModelRoutingRecord) { row.Routes[0].ModelRevisionID = testNextResourceULID },
		"routes without revision": func(row *ModelRoutingRecord) { row.Revision = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			row := modelRoutingFixture(testFirstResourceULID, testExtraResourceULID)
			mutate(&row)
			catalog, err := NewModelRoutingCatalog(modelRoutingRepositoryStub(func(context.Context, ListQuery) ([]ModelRoutingRecord, error) {
				return []ModelRoutingRecord{row}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := catalog.ListModelRouting(context.Background(), ScopedPageRequest{TenantID: "ten_" + testTenantULID}); err == nil {
				t.Fatal("accepted inconsistent model routing row")
			}
		})
	}
}

func TestModelRoutingRejectsInvalidPageBeforeRepository(t *testing.T) {
	catalog, err := NewModelRoutingCatalog(modelRoutingRepositoryStub(func(context.Context, ListQuery) ([]ModelRoutingRecord, error) {
		t.Fatal("repository reached")
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []ScopedPageRequest{
		{TenantID: "bad"},
		{TenantID: "ten_" + testTenantULID, After: "chn_" + testFirstResourceULID},
		{TenantID: "ten_" + testTenantULID, Limit: MaxPageLimit + 1},
	} {
		if _, err := catalog.ListModelRouting(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("request=%+v err=%v", request, err)
		}
	}
}
