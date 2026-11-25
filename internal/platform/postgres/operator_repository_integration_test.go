package postgres

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/controlplane"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestPostgresOperatorCreateClientKeyProjectsPublicModelsAndRollsBack(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOperatorRepository() error = %v", err)
	}
	var publicModelID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT id FROM public_models WHERE tenant_id = $1 AND public_id = 'image-pro'`, fixture.tenantID).Scan(&publicModelID); err != nil {
		t.Fatalf("load Public Model ID: %v", err)
	}

	generated, err := clientkey.Generate(fixture.pepper)
	if err != nil {
		t.Fatalf("generate Client Key: %v", err)
	}
	createdID := ulid.Make().String()
	created, err := repository.CreateClientKey(ctx, controlplane.ClientKeyCreate{
		TenantID: fixture.tenantID, Status: "ACTIVE",
	}, createdID, generated.KeyPrefix, generated.SecretHash[:], []string{publicModelID})
	if err != nil {
		t.Fatalf("CreateClientKey() error = %v", err)
	}
	if len(created.AllowedModels) != 1 || created.AllowedModels[0] != "image-pro" {
		t.Fatalf("created AllowedModels = %v, want public model IDs", created.AllowedModels)
	}

	keys, err := repository.ListClientKeys(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, Limit: 32})
	if err != nil {
		t.Fatalf("ListClientKeys() error = %v", err)
	}
	var listed *controlplane.ClientKeyRecord
	for index := range keys {
		if keys[index].ID == createdID {
			listed = &keys[index]
			break
		}
	}
	if listed == nil || len(listed.AllowedModels) != 1 || listed.AllowedModels[0] != created.AllowedModels[0] {
		t.Fatalf("listed Client Key = %+v, want same public model projection as create", listed)
	}

	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatalf("NewClientKeyAuthenticator() error = %v", err)
	}
	authenticated, err := authenticator.Authenticate(ctx, generated.Token)
	if err != nil {
		t.Fatalf("Authenticate(created token) error = %v", err)
	}
	if authenticated.TenantID != mustPublicID(t, fixture.tenantID, idPrefixTenant) || authenticated.ClientKeyID != mustPublicID(t, createdID, idPrefixClientKey) {
		t.Fatalf("authenticated Client = %+v", authenticated)
	}
	var storedPrefix string
	var storedHash []byte
	if err := fixture.pool.QueryRow(ctx, `SELECT key_prefix, secret_hash FROM client_keys WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, createdID).Scan(&storedPrefix, &storedHash); err != nil {
		t.Fatalf("read stored Client Key verifier: %v", err)
	}
	if storedPrefix != generated.KeyPrefix || !bytes.Equal(storedHash, generated.SecretHash[:]) || bytes.Equal(storedHash, []byte(generated.Token)) {
		t.Fatalf("stored verifier = prefix %q hash length %d, plaintext was persisted or verifier changed", storedPrefix, len(storedHash))
	}

	otherTenantID := ulid.Make().String()
	otherModelID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'Other Client Key Tenant')`, otherTenantID); err != nil {
		t.Fatalf("seed other Tenant: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `INSERT INTO public_models (id, tenant_id, public_id) VALUES ($1, $2, 'other-image')`, otherModelID, otherTenantID); err != nil {
		t.Fatalf("seed other Public Model: %v", err)
	}
	crossTenantID := ulid.Make().String()
	crossTenantKey, err := clientkey.Generate(fixture.pepper)
	if err != nil {
		t.Fatalf("generate cross-tenant Client Key: %v", err)
	}
	_, err = repository.CreateClientKey(ctx, controlplane.ClientKeyCreate{
		TenantID: fixture.tenantID, Status: "ACTIVE",
	}, crossTenantID, crossTenantKey.KeyPrefix, crossTenantKey.SecretHash[:], []string{otherModelID})
	if !errors.Is(err, controlplane.ErrClientKeyModelNotFound) {
		t.Fatalf("cross-tenant grant error = %v, want ErrClientKeyModelNotFound", err)
	}
	assertClientKeyAbsent(t, ctx, fixture.pool, fixture.tenantID, crossTenantID)

}

func assertClientKeyAbsent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantID, clientKeyID string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM client_keys WHERE tenant_id = $1 AND id = $2)`, tenantID, clientKeyID).Scan(&exists); err != nil {
		t.Fatalf("check Client Key rollback: %v", err)
	}
	if exists {
		t.Fatalf("Client Key %q remained after failed transaction", clientKeyID)
	}
}

func TestPostgresOperatorCatalogListsBoundedTenantScopedMetadata(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	otherTenantID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx,
		`INSERT INTO tenants (id, name) VALUES ($1, 'Other Operator Tenant')`,
		otherTenantID,
	); err != nil {
		t.Fatalf("seed other Tenant: %v", err)
	}

	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOperatorRepository() error = %v", err)
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatalf("CheckOperatorSchema() error = %v", err)
	}
	catalog, err := controlplane.NewCatalog(repository)
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	firstPage, err := catalog.ListTenants(ctx, controlplane.PageRequest{Limit: 1})
	if err != nil {
		t.Fatalf("ListTenants(first page) error = %v", err)
	}
	if len(firstPage.Data) != 1 || firstPage.NextAfter == "" {
		t.Fatalf("first Tenant page = %+v, want one row and a cursor", firstPage)
	}
	secondPage, err := catalog.ListTenants(ctx, controlplane.PageRequest{Limit: 1, After: firstPage.NextAfter})
	if err != nil {
		t.Fatalf("ListTenants(second page) error = %v", err)
	}
	if len(secondPage.Data) != 1 || secondPage.NextAfter != "" || secondPage.Data[0].ID == firstPage.Data[0].ID {
		t.Fatalf("second Tenant page = %+v, want the remaining row", secondPage)
	}

	keys, err := repository.ListClientKeys(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, Limit: 2})
	if err != nil {
		t.Fatalf("ListClientKeys() error = %v", err)
	}
	if len(keys) != 1 || keys[0].TenantID != fixture.tenantID || len(keys[0].AllowedModels) != 1 {
		t.Fatalf("Client Keys = %+v", keys)
	}

	models, err := repository.ListPublicModels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, Limit: 2})
	if err != nil {
		t.Fatalf("ListPublicModels() error = %v", err)
	}
	if len(models) != 1 || models[0].TenantID != fixture.tenantID || models[0].ActiveRevisionID == nil {
		t.Fatalf("Public Models = %+v", models)
	}
	revisions, err := repository.ListModelRevisions(ctx, controlplane.ListQuery{
		TenantID: fixture.tenantID,
		ParentID: models[0].ID,
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("ListModelRevisions() error = %v", err)
	}
	if len(revisions) != 1 || revisions[0].ID != *models[0].ActiveRevisionID || revisions[0].Capabilities.MediaKind != media.KindImage {
		t.Fatalf("Model Revisions = %+v", revisions)
	}

	channels, err := repository.ListChannels(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, Limit: 2})
	if err != nil {
		t.Fatalf("ListChannels() error = %v", err)
	}
	if len(channels) != 1 || channels[0].TenantID != fixture.tenantID || channels[0].TotalCount != 1 {
		t.Fatalf("Channels = %+v", channels)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE provider_credentials
		SET secret_envelope = $3, key_version = 'operator-test-v1'
		WHERE tenant_id = $1 AND channel_id = $2`,
		fixture.tenantID,
		channels[0].ID,
		[]byte("credential-envelope-must-not-be-returned"),
	); err != nil {
		t.Fatalf("configure Credential envelope: %v", err)
	}
	credentials, err := repository.ListCredentials(ctx, controlplane.ListQuery{
		TenantID: fixture.tenantID,
		ParentID: channels[0].ID,
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("ListCredentials() error = %v", err)
	}
	if len(credentials) != 1 || !credentials[0].SecretConfigured || credentials[0].KeyVersion == nil || *credentials[0].KeyVersion != "operator-test-v1" {
		t.Fatalf("Credentials = %+v", credentials)
	}

	routes, err := repository.ListRoutes(ctx, controlplane.ListQuery{
		TenantID: fixture.tenantID,
		ParentID: revisions[0].ID,
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("ListRoutes() error = %v", err)
	}
	if len(routes) != 1 || routes[0].ChannelID != channels[0].ID || routes[0].ModelRevisionID != revisions[0].ID {
		t.Fatalf("Routes = %+v", routes)
	}

	otherChannels, err := repository.ListChannels(ctx, controlplane.ListQuery{TenantID: otherTenantID, Limit: 2})
	if err != nil {
		t.Fatalf("ListChannels(other Tenant) error = %v", err)
	}
	if len(otherChannels) != 0 {
		t.Fatalf("other Tenant Channels = %+v, want none", otherChannels)
	}
}

func TestPostgresOperatorModelRevisionWritesAreLockedAndTenantScoped(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOperatorRepository() error = %v", err)
	}

	publicModelID := ulid.Make().String()
	model, err := repository.CreatePublicModel(ctx, controlplane.PublicModelCreate{
		TenantID: fixture.tenantID, PublicID: "image-operator-test", Status: "ACTIVE",
	}, publicModelID)
	if err != nil {
		t.Fatalf("CreatePublicModel() error = %v", err)
	}
	if model.ActiveRevisionID != nil {
		t.Fatalf("new Public Model active revision = %v, want nil", model.ActiveRevisionID)
	}

	baseRequest := func() controlplane.ModelRevisionCreate {
		return controlplane.ModelRevisionCreate{
			TenantID: fixture.tenantID, PublicModelID: publicModelID, Status: "PUBLISHED",
			SchedulingDomainID: "images", Capabilities: intake.Capabilities{
				MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate, media.OperationEdit},
				MaxOutputs: 3, MaxInputs: 2, MaxWidth: 2048, MaxHeight: 1024, SupportsMask: true,
				AllowedAspectRatios: []string{"1:1", "2:1"}, AllowedQualities: []string{"standard"}, AllowedProviderOptions: []string{"seed"},
			},
			PartialOutputPolicy: "REQUIRE_ALL",
		}
	}

	firstID := ulid.Make().String()
	first, err := repository.CreateModelRevision(ctx, baseRequest(), firstID)
	if err != nil {
		t.Fatalf("CreateModelRevision(first) error = %v", err)
	}
	if first.Revision != 1 || first.ID != firstID {
		t.Fatalf("first Model Revision = %+v, want revision 1", first)
	}
	storedRevisions, err := repository.ListModelRevisions(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, ParentID: publicModelID, Limit: 10})
	if err != nil {
		t.Fatalf("ListModelRevisions after creation: %v", err)
	}
	if len(storedRevisions) != 1 || !reflect.DeepEqual(storedRevisions[0].Capabilities, baseRequest().Capabilities) {
		t.Fatalf("Model Revision capabilities changed after storage: got %+v, want %+v", storedRevisions, baseRequest().Capabilities)
	}
	var activeRevisionID *string
	if err := fixture.pool.QueryRow(ctx, `SELECT active_revision_id FROM public_models WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, publicModelID).Scan(&activeRevisionID); err != nil {
		t.Fatalf("read first active revision: %v", err)
	}
	if activeRevisionID == nil || *activeRevisionID != firstID {
		t.Fatalf("first active revision = %v, want %q", activeRevisionID, firstID)
	}

	secondID := ulid.Make().String()
	second, err := repository.CreateModelRevision(ctx, baseRequest(), secondID)
	if err != nil {
		t.Fatalf("CreateModelRevision(second) error = %v", err)
	}
	if second.Revision != 2 || second.ID != secondID {
		t.Fatalf("second Model Revision = %+v, want revision 2", second)
	}
	activeRevisionID = nil
	if err := fixture.pool.QueryRow(ctx, `SELECT active_revision_id FROM public_models WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, publicModelID).Scan(&activeRevisionID); err != nil {
		t.Fatalf("read active revision after second: %v", err)
	}
	if activeRevisionID == nil || *activeRevisionID != firstID {
		t.Fatalf("active revision changed after second write = %v, want %q", activeRevisionID, firstID)
	}

	concurrentModelID := ulid.Make().String()
	if _, err := repository.CreatePublicModel(ctx, controlplane.PublicModelCreate{TenantID: fixture.tenantID, PublicID: "image-operator-concurrent", Status: "ACTIVE"}, concurrentModelID); err != nil {
		t.Fatalf("CreatePublicModel(concurrent) error = %v", err)
	}
	const workers = 16
	type revisionResult struct {
		record controlplane.ModelRevisionRecord
		err    error
	}
	results := make(chan revisionResult, workers)
	start := make(chan struct{})
	var wait sync.WaitGroup
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			<-start
			result, createErr := repository.CreateModelRevision(ctx, func() controlplane.ModelRevisionCreate {
				request := baseRequest()
				request.PublicModelID = concurrentModelID
				return request
			}(), ulid.Make().String())
			results <- revisionResult{record: result, err: createErr}
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	revisions := make([]int, 0, workers)
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent CreateModelRevision() error = %v", result.err)
		}
		revisions = append(revisions, result.record.Revision)
	}
	sort.Ints(revisions)
	for index, revision := range revisions {
		want := index + 1
		if revision != want {
			t.Fatalf("concurrent revision numbers = %v, want 1..%d", revisions, workers)
		}
	}

	otherTenantID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'Other Model Tenant')`, otherTenantID); err != nil {
		t.Fatalf("seed other Tenant: %v", err)
	}
	request := baseRequest()
	request.TenantID = otherTenantID
	if _, err := repository.CreateModelRevision(ctx, request, ulid.Make().String()); !errors.Is(err, controlplane.ErrPublicModelNotFound) {
		t.Fatalf("cross-tenant Model Revision error = %v, want ErrPublicModelNotFound", err)
	}
}

func TestPostgresOperatorRouteWritesEnforceParentsAndUniqueness(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOperatorRepository() error = %v", err)
	}
	var modelRevisionID string
	if err := fixture.pool.QueryRow(ctx, `
		SELECT model_revision_id
		FROM jobs
		WHERE tenant_id = $1 AND id = $2`, fixture.tenantID, fixture.jobID).Scan(&modelRevisionID); err != nil {
		t.Fatalf("load Model Revision ID: %v", err)
	}
	channelID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO channels (id, tenant_id, name, protocol, max_remote_operations)
		VALUES ($1, $2, 'Operator Route Channel', 'FAKE', 19)`, channelID, fixture.tenantID); err != nil {
		t.Fatalf("seed Route Channel: %v", err)
	}
	request := controlplane.RouteCreate{
		TenantID: fixture.tenantID, ModelRevisionID: modelRevisionID, ChannelID: channelID,
		Priority: 4, Weight: 3, UpstreamModelID: "fake-image-v1", AdapterRevision: "fake/v1",

		Status: "ACTIVE",
	}
	record, err := repository.CreateRoute(ctx, request)
	if err != nil {
		t.Fatalf("CreateRoute() error = %v", err)
	}
	if record.ChannelID != channelID || record.ModelRevisionID != modelRevisionID || record.Priority != request.Priority || record.Weight != request.Weight {
		t.Fatalf("created Route = %+v", record)
	}
	if _, err := repository.CreateRoute(ctx, request); !errors.Is(err, controlplane.ErrRouteConflict) {
		t.Fatalf("duplicate Route error = %v, want ErrRouteConflict", err)
	}
	missingChannel := request
	missingChannel.ChannelID = ulid.Make().String()
	if _, err := repository.CreateRoute(ctx, missingChannel); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("missing Channel error = %v, want ErrChannelNotFound", err)
	}
	routes, err := repository.ListRoutes(ctx, controlplane.ListQuery{TenantID: fixture.tenantID, ParentID: modelRevisionID, Limit: 32})
	if err != nil {
		t.Fatalf("ListRoutes() error = %v", err)
	}
	found := false
	for _, route := range routes {
		if route.ChannelID == channelID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("ListRoutes() = %+v, created Route was not returned", routes)
	}
}
