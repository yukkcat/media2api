package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestPostgresChannelModelsCurrentMappingsPaginationAndTenantIsolation(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "catalog channel", Protocol: "FAKE", Status: "ACTIVE", MaxRemoteOperations: 4}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	createModel := func(name, status string, withRoute bool) (controlplane.PublicModelRecord, controlplane.ModelRevisionRecord) {
		t.Helper()
		model, err := repository.CreatePublicModel(ctx, controlplane.PublicModelCreate{TenantID: fixture.tenantID, PublicID: name, Status: "ACTIVE"}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		revision, err := repository.CreateModelRevision(ctx, controlplane.ModelRevisionCreate{TenantID: fixture.tenantID, PublicModelID: model.ID, Status: "PUBLISHED", SchedulingDomainID: "m2a:{img:000}", Capabilities: intake.Capabilities{MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate}, MaxOutputs: 1, MaxWidth: 4096, MaxHeight: 4096}, PartialOutputPolicy: "REQUIRE_ALL"}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		if withRoute {
			_, err = repository.CreateRoute(ctx, controlplane.RouteCreate{TenantID: fixture.tenantID, ModelRevisionID: revision.ID, ChannelID: channel.ID, UpstreamModelID: "upstream-" + name, AdapterRevision: "fake/v1", Weight: 2, Status: status})
			if err != nil {
				t.Fatal(err)
			}
		}
		if status == "DISABLED" {
			if _, err := fixture.pool.Exec(ctx, `UPDATE public_models SET status='DISABLED' WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, model.ID); err != nil {
				t.Fatal(err)
			}
		}
		return model, revision
	}
	first, firstRevision := createModel("first", "ACTIVE", true)
	second, _ := createModel("second", "DISABLED", true)
	createModel("unrouted", "ACTIVE", false)
	// A route on a different, non-current revision must not duplicate the model.
	staged, err := repository.CreateModelRevision(ctx, controlplane.ModelRevisionCreate{TenantID: fixture.tenantID, PublicModelID: first.ID, Status: "PUBLISHED", SchedulingDomainID: firstRevision.SchedulingDomainID, Capabilities: firstRevision.Capabilities, PartialOutputPolicy: firstRevision.PartialOutputPolicy}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = repository.CreateRoute(ctx, controlplane.RouteCreate{TenantID: fixture.tenantID, ModelRevisionID: staged.ID, ChannelID: channel.ID, UpstreamModelID: "staged-model", AdapterRevision: "fake/v1", Weight: 1, Status: "ACTIVE"})
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := controlplane.NewChannelModelsCatalog(repository)
	request := controlplane.ChildPageRequest{TenantID: mustPublicID(t, fixture.tenantID, idPrefixTenant), ParentID: "chn_" + channel.ID, Limit: 1}
	page, err := catalog.ListChannelModels(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Model.ID != first.ID || page.Data[0].Revision.ID != firstRevision.ID || page.NextAfter != "pm_"+first.ID {
		t.Fatalf("first page=%+v", page)
	}
	if page.Data[0].Route.UpstreamModelID != "upstream-first" || page.Data[0].Revision.Capabilities.MaxWidth != 4096 {
		t.Fatalf("projection=%+v", page.Data[0])
	}
	request.After = page.NextAfter
	page, err = catalog.ListChannelModels(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Model.ID != second.ID || page.Data[0].Route.Status != "DISABLED" || page.NextAfter != "" {
		t.Fatalf("second page=%+v", page)
	}
	for _, query := range []controlplane.ListQuery{{TenantID: ulid.Make().String(), ParentID: channel.ID, Limit: 20}, {TenantID: fixture.tenantID, ParentID: ulid.Make().String(), Limit: 20}} {
		if _, err := repository.ListChannelModels(ctx, query); !errors.Is(err, controlplane.ErrChannelNotFound) {
			t.Fatalf("missing/cross-tenant err=%v", err)
		}
	}
	// A current pointer change changes this projection without altering old routes.
	if _, err := fixture.pool.Exec(ctx, `UPDATE public_models SET active_revision_id=$1 WHERE tenant_id=$2 AND id=$3`, staged.ID, fixture.tenantID, first.ID); err != nil {
		t.Fatal(err)
	}
	request.After = ""
	page, err = catalog.ListChannelModels(ctx, request)
	if err != nil || len(page.Data) != 1 || page.Data[0].Revision.ID != staged.ID || page.Data[0].Route.UpstreamModelID != "staged-model" {
		t.Fatalf("switched=%+v err=%v", page, err)
	}

	// List totals count current configured aliases, including disabled mappings,
	// without counting older revisions, deleted models, or a model-page limit.
	empty, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "empty channel", Protocol: "FAKE", Status: "ACTIVE"}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	assertCounts := func(want int64) {
		t.Helper()
		channels, err := repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		counts := make(map[string]int64, len(channels))
		for _, item := range channels {
			counts[item.ID] = item.ModelCount
		}
		if count, ok := counts[channel.ID]; !ok || count != want {
			t.Fatalf("configured model count=%d present=%t want=%d", count, ok, want)
		}
		if count, ok := counts[empty.ID]; !ok || count != 0 {
			t.Fatalf("empty channel count=%d present=%t", count, ok)
		}
	}
	assertCounts(2)
	deleted, _ := createModel("deleted", "ACTIVE", true)
	if _, err := fixture.pool.Exec(ctx, `UPDATE public_models SET status='DISABLED', active_revision_id=NULL, deleted_at=clock_timestamp() WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	assertCounts(2)
	for index := range 23 {
		createModel(fmt.Sprintf("alias-%d", index), "ACTIVE", true)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE model_revision_routes SET upstream_model_id='shared-upstream' WHERE tenant_id=$1 AND channel_id=$2`, fixture.tenantID, channel.ID); err != nil {
		t.Fatal(err)
	}
	assertCounts(25)
}
