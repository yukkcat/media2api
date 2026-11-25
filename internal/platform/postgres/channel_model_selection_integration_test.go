package postgres

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
)

func TestPostgresChannelModelSelectionAtomicImportReuseAndRemoval(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, _ := NewOperatorRepository(fixture.pool)
	manager := channelSelectionIntegrationManager(t, repository)
	var err error
	createChannel := func(protocol, adapter string) controlplane.ChannelRecord {
		channel, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "selection", Protocol: protocol, AdapterRevision: adapter, Status: "ACTIVE", MaxRemoteOperations: 10}, ulid.Make().String())
		if err != nil {
			t.Fatal(err)
		}
		return channel
	}
	first := createChannel("OPENAI", "openai-images-v1")
	second := createChannel("GEMINI", "gemini-native/v1")
	save := func(channel controlplane.ChannelRecord, add []string, remove []string) (controlplane.ChannelRecord, error) {
		return manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + fixture.tenantID, ChannelID: "chn_" + channel.ID, ExpectedVersion: channel.ConfigVersion, Add: add, RemoveRevisionIDs: remove, Actor: "integration-test"})
	}
	list := func(channel controlplane.ChannelRecord) []controlplane.ChannelModelRecord {
		rows, err := repository.ListChannelModels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, ParentID: channel.ID, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	longID := "vendor/" + strings.Repeat("m", 140) + "@latest"
	first, err = save(first, []string{"gpt-image-1", longID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := list(first)
	if len(rows) != 2 || first.ConfigVersion != 2 {
		t.Fatalf("rows=%d version=%d", len(rows), first.ConfigVersion)
	}
	for _, row := range rows {
		if row.Model.PublicID != row.Route.UpstreamModelID || row.Route.Status != "ACTIVE" || row.Revision.Capabilities.MaxWidth != 0 || !row.Revision.Capabilities.SupportsMask {
			t.Fatalf("unexpected imported mapping: %+v", row)
		}
		if err := intake.ValidateEffectiveRequest(media.Request{PublicModelID: row.Model.PublicID, Kind: media.KindImage, Operation: media.OperationEdit, Output: media.OutputOptions{Count: 8, Width: 5000, Height: 4000}}, row.Revision.Capabilities); err != nil {
			t.Fatalf("import introduced supplier limits: %v", err)
		}
	}
	first, err = save(first, []string{"gpt-image-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list(first)) != 2 {
		t.Fatal("repeat import duplicated routes")
	}
	second, err = save(second, []string{"gpt-image-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	shared := list(second)[0]
	var original controlplane.ChannelModelRecord
	for _, row := range list(first) {
		if row.Model.PublicID == "gpt-image-1" {
			original = row
		}
	}
	if shared.Model.ID != original.Model.ID || shared.Revision.ID != original.Revision.ID || shared.Route.AdapterRevision != "gemini-native/v1" {
		t.Fatalf("not reused: %+v", shared)
	}
	// A late failing removal must roll back the earlier imported model.
	_, err = save(first, []string{"must-rollback"}, []string{"mr_" + ulid.Make().String()})
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("rollback error=%v", err)
	}
	var count int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM public_models WHERE tenant_id=$1 AND public_id='must-rollback'`, fixture.tenantID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial import persisted: %d %v", count, err)
	}
	first, err = save(first, nil, []string{"mr_" + original.Revision.ID})
	if err != nil {
		t.Fatal(err)
	}
	if list(second)[0].Route.Status != "ACTIVE" {
		t.Fatal("removal affected another channel")
	}
	for _, row := range list(first) {
		if row.Model.ID == original.Model.ID {
			t.Fatal("removal not applied")
		}
	}
	first, err = save(first, []string{"gpt-image-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list(first)) != 2 {
		t.Fatal("reselect duplicated models")
	}
	var oldStatus string
	if err := fixture.pool.QueryRow(ctx, `SELECT status FROM model_revision_routes WHERE tenant_id=$1 AND channel_id=$2 AND model_revision_id=$3`, fixture.tenantID, first.ID, original.Revision.ID).Scan(&oldStatus); err != nil || oldStatus != "ACTIVE" {
		t.Fatalf("old route changed during removal/restore: %s %v", oldStatus, err)
	}
	for _, row := range list(first) {
		if row.Model.ID == original.Model.ID {
			original = row
		}
	}
	// Changed upstream aliases must not be silently overwritten by a bulk import.
	_, err = fixture.pool.Exec(ctx, `UPDATE model_revision_routes SET upstream_model_id='private-alias-target' WHERE tenant_id=$1 AND channel_id=$2 AND model_revision_id=$3`, fixture.tenantID, first.ID, original.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = save(first, []string{"gpt-image-1"}, nil)
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("alias collision=%v", err)
	}
	// Tenant spoofing cannot touch any channel or create orphaned models.
	_, err = manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + ulid.Make().String(), ChannelID: "chn_" + first.ID, ExpectedVersion: first.ConfigVersion, Add: []string{"tenant-leak"}, Actor: "test"})
	if !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("tenant isolation=%v", err)
	}
	// Two edits from the same version cannot both commit.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, name := range []string{"concurrent-a", "concurrent-b"} {
		wg.Add(1)
		go func(name string) { defer wg.Done(); _, err := save(second, []string{name}, nil); errs <- err }(name)
	}
	wg.Wait()
	close(errs)
	success, conflict := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else if errors.Is(err, controlplane.ErrChannelVersionConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("concurrency=%d/%d", success, conflict)
	}
	var revisions int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM model_revisions WHERE tenant_id=$1 AND public_model_id=$2`, fixture.tenantID, original.Model.ID).Scan(&revisions); err != nil || revisions != 4 {
		t.Fatalf("revisions changed: %d %v", revisions, err)
	}
	var currentVersion int64
	if err := fixture.pool.QueryRow(ctx, `SELECT config_version FROM channels WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, first.ID).Scan(&currentVersion); err != nil || currentVersion != first.ConfigVersion {
		t.Fatalf("channel version=%d want=%d err=%v", currentVersion, first.ConfigVersion, err)
	}
	// A template cannot override a channel's exact published plugin binding.
	custom := createChannel("OPENAI", "openai-images-v1")
	_, err = manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + fixture.tenantID, ChannelID: "chn_" + custom.ID, ExpectedVersion: custom.ConfigVersion, Add: []string{"missing-template"}, TemplateRevision: "missing-template", Actor: "test"})
	if !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("missing template=%v", err)
	}
	if len(list(custom)) != 0 {
		t.Fatal("partial custom import")
	}
}

func channelSelectionIntegrationManager(t *testing.T, repository *OperatorRepository) *controlplane.ChannelModelSelectionManager {
	t.Helper()
	var descriptors []controlplane.PluginDescriptor
	for _, entry := range providerbuiltin.DefaultCatalog().CodePluginDescriptors() {
		descriptors = append(descriptors, controlplane.PluginDescriptor{Manifest: entry.Manifest, Origin: entry.Origin, ProviderBinding: &controlplane.PluginProviderBinding{Protocol: entry.Protocol, AdapterRevision: entry.AdapterRevision}})
	}
	plugins, err := controlplane.NewPluginCatalog(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewChannelModelSelectionManager(repository, idgen.NewULIDGenerator(clock.System{}), plugins, "m2a:{img:000}")
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestPostgresChannelModelSelectionMappingsPreserveSnapshotsAndRollback(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, _ := NewOperatorRepository(fixture.pool)
	manager := channelSelectionIntegrationManager(t, repository)
	first, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "mapping", Protocol: "OPENAI", Status: "ACTIVE", MaxRemoteOperations: 10}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	second, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "other mapping", Protocol: "GEMINI", AdapterRevision: "gemini-native/v1", Status: "ACTIVE", MaxRemoteOperations: 10}, ulid.Make().String())
	if err != nil {
		t.Fatal(err)
	}
	var originalRevision, modelID string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id,public_model_id FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&originalRevision, &modelID); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateRoute(ctx, controlplane.RouteCreate{TenantID: fixture.tenantID, ModelRevisionID: originalRevision, ChannelID: first.ID, Weight: 1, UpstreamModelID: "vendor/image-v1", AdapterRevision: "plugin/legacy/v1", Status: "ACTIVE"}); err != nil {
		t.Fatal(err)
	}
	// Emulate configurations written before plugin edits migrated active routes.
	first.AdapterRevision = "openai-images-v1"
	if _, err := fixture.pool.Exec(ctx, `UPDATE channels SET adapter_revision=$3 WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, first.ID, first.AdapterRevision); err != nil {
		t.Fatal(err)
	}
	readSnapshot := func(revision string) string {
		t.Helper()
		var value string
		if err := fixture.pool.QueryRow(ctx, `SELECT jsonb_agg(to_jsonb(r) ORDER BY channel_id)::text FROM model_revision_routes r WHERE tenant_id=$1 AND model_revision_id=$2`, fixture.tenantID, revision).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	originalRoutes := readSnapshot(originalRevision)
	save := func(channel controlplane.ChannelRecord, mappings []controlplane.ChannelModelMapping, remove []string) (controlplane.ChannelRecord, error) {
		return manager.SaveChannelModelSelection(ctx, controlplane.ChannelModelSelection{TenantID: "ten_" + fixture.tenantID, ChannelID: "chn_" + channel.ID, ExpectedVersion: channel.ConfigVersion, Mappings: mappings, RemoveRevisionIDs: remove, Actor: "mapping-test"})
	}
	list := func(channel controlplane.ChannelRecord, publicID string) controlplane.ChannelModelRecord {
		t.Helper()
		rows, err := repository.ListChannelModels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, ParentID: channel.ID, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Model.PublicID == publicID {
				return row
			}
		}
		t.Fatalf("missing mapping %s", publicID)
		return controlplane.ChannelModelRecord{}
	}
	priority, weight := 4, 7
	first, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "vendor/image-v2", ExpectedRevisionID: "mr_" + originalRevision, Priority: &priority, Weight: &weight}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edited := list(first, "image-pro")
	if edited.Revision.ID == originalRevision || edited.Model.ID != modelID || edited.Route.UpstreamModelID != "vendor/image-v2" || edited.Route.AdapterRevision != first.AdapterRevision || edited.Route.Priority != priority || edited.Route.Weight != weight {
		t.Fatalf("mapping did not preserve limits/model identity: %+v", edited)
	}
	if readSnapshot(originalRevision) != originalRoutes {
		t.Fatal("mapping rewrote an accepted Job route snapshot")
	}
	priority = 9
	first, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "vendor/image-v2", ExpectedRevisionID: "mr_" + edited.Revision.ID, Priority: &priority}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edited = list(first, "image-pro")
	if edited.Route.Priority != 9 || edited.Route.Weight != weight {
		t.Fatalf("omitted strategy fields did not preserve their values: %+v", edited.Route)
	}
	_, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "vendor/image-v2", Priority: &priority}}, nil)
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("strategy update without expected revision=%v", err)
	}
	// A newly attached channel gets its own copied revision; an accepted Job
	// cannot acquire a new routing candidate after acceptance.
	editedRoutes := readSnapshot(edited.Revision.ID)
	second, err = save(second, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "gemini/image"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	shared := list(second, "image-pro")
	if shared.Revision.ID == edited.Revision.ID || shared.Model.ID != modelID || readSnapshot(edited.Revision.ID) != editedRoutes {
		t.Fatal("new channel modified the prior routing snapshot")
	}
	if shared.Route.Priority != 0 || shared.Route.Weight != 1 {
		t.Fatalf("new route defaults=%+v", shared.Route)
	}
	if list(first, "image-pro").Route.UpstreamModelID != "vendor/image-v2" {
		t.Fatal("adding another channel changed this mapping")
	}
	// A revision changed by another channel is a conflict even if this channel's
	// optimistic version has not changed.
	_, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "stale-target", ExpectedRevisionID: "mr_" + edited.Revision.ID}}, nil)
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("stale revision=%v", err)
	}
	_, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "unguarded-target"}}, nil)
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("missing revision guard=%v", err)
	}
	// Renaming a channel's public name creates/attaches the new public resource
	// and removes only this channel from the old resource.
	sharedRoutes := readSnapshot(shared.Revision.ID)
	first, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "studio-image", UpstreamModelID: "vendor/image-v2"}}, []string{"mr_" + shared.Revision.ID})
	if err != nil {
		t.Fatal(err)
	}
	renamed := list(first, "studio-image")
	removed := list(second, "image-pro")
	remaining, listErr := repository.ListChannelModels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, ParentID: first.ID, Limit: 100})
	if listErr != nil || len(remaining) != 1 || remaining[0].Model.PublicID != "studio-image" {
		t.Fatalf("removed mapping remains: %+v %v", remaining, listErr)
	}
	if renamed.Model.ID == modelID || removed.Model.ID != modelID || removed.Revision.ID == shared.Revision.ID || readSnapshot(shared.Revision.ID) != sharedRoutes {
		t.Fatal("rename mutated the original public resource or route")
	}
	if list(second, "image-pro").Route.UpstreamModelID != "gemini/image" || list(second, "image-pro").Route.Status != "ACTIVE" {
		t.Fatal("rename affected the other channel")
	}
	removedRoutes := readSnapshot(removed.Revision.ID)
	first, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "image-pro", UpstreamModelID: "vendor/image-v2"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	restored := list(first, "image-pro")
	if restored.Route.Status != "ACTIVE" || restored.Revision.ID == removed.Revision.ID || restored.Route.Priority != 0 || restored.Route.Weight != 1 || readSnapshot(removed.Revision.ID) != removedRoutes {
		t.Fatal("restore rewrote the disabled revision")
	}
	// Force a failure after both creating a model and publishing an edit.
	beforeRollback := readSnapshot(restored.Revision.ID)
	var beforeCount int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM model_revisions WHERE tenant_id=$1`, fixture.tenantID).Scan(&beforeCount); err != nil {
		t.Fatal(err)
	}
	_, err = save(first, []controlplane.ChannelModelMapping{{PublicID: "a-must-rollback", UpstreamModelID: "new"}, {PublicID: "image-pro", UpstreamModelID: "must-rollback", ExpectedRevisionID: "mr_" + restored.Revision.ID}}, []string{"mr_" + ulid.Make().String()})
	if !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("rollback error=%v", err)
	}
	var afterCount, orphanCount int
	var currentVersion int64
	if err := fixture.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM model_revisions WHERE tenant_id=$1),(SELECT count(*) FROM public_models WHERE tenant_id=$1 AND public_id='a-must-rollback'),config_version FROM channels WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, first.ID).Scan(&afterCount, &orphanCount, &currentVersion); err != nil {
		t.Fatal(err)
	}
	if afterCount != beforeCount || orphanCount != 0 || currentVersion != first.ConfigVersion || list(first, "image-pro").Revision.ID != restored.Revision.ID || readSnapshot(restored.Revision.ID) != beforeRollback {
		t.Fatal("partial mapping edit persisted")
	}
	if saved := list(first, "studio-image"); saved.Model.ID != renamed.Model.ID || saved.Revision.ID != renamed.Revision.ID || saved.Route.UpstreamModelID != "vendor/image-v2" || saved.Route.Status != "ACTIVE" {
		t.Fatalf("renamed mapping changed: %+v", saved)
	}
	var jobRevision string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, fixture.jobID).Scan(&jobRevision); err != nil || jobRevision != originalRevision || readSnapshot(originalRevision) != originalRoutes {
		t.Fatalf("accepted job snapshot changed: %s %v", jobRevision, err)
	}
}
