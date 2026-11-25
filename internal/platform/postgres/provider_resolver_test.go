package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/openai"
	"github.com/yukkcat/media2api/internal/provider/secrets"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	"github.com/yukkcat/media2api/internal/providertemplatecatalog"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type providerCredentialQueryStub struct {
	row   postgresdb.ResolveProviderCredentialRow
	err   error
	calls *atomic.Int32
}

func (stub providerCredentialQueryStub) ResolveProviderCredential(context.Context, postgresdb.ResolveProviderCredentialParams) (postgresdb.ResolveProviderCredentialRow, error) {
	if stub.calls != nil {
		stub.calls.Add(1)
	}
	return stub.row, stub.err
}

func TestProviderResolverBuildsOpenAIAndGeminiAdaptersFromEncryptedMaterial(t *testing.T) {
	t.Parallel()

	key := []byte("0123456789abcdef0123456789abcdef")
	keyring, err := secrets.NewSingleKeyring("v1", key)
	if err != nil {
		t.Fatal(err)
	}
	httpClient, err := httpx.New(httpx.Config{MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		protocol string
		secret   []byte
		wantType any
	}{
		{name: "openai raw key", protocol: "OPENAI", secret: []byte("openai-secret"), wantType: (*openai.Executor)(nil)},
		{name: "gemini json key", protocol: "GEMINI", secret: []byte(`{"api_key":"gemini-secret","api_version":"v1"}`), wantType: (*gemini.Executor)(nil)},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			snapshot := resolverSnapshot(test.protocol)
			envelope, sealErr := keyring.Seal("v1", test.secret, credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
			if sealErr != nil {
				t.Fatal(sealErr)
			}
			baseURL := "https://relay.example.test/api"
			resolver, resolverErr := newProviderResolver(providerCredentialQueryStub{row: postgresdb.ResolveProviderCredentialRow{
				ChannelID:           snapshot.ChannelID,
				ChannelTenantID:     snapshot.TenantID,
				Protocol:            test.protocol,
				BaseUrl:             &baseURL,
				ChannelStatus:       "ACTIVE",
				CredentialID:        snapshot.CredentialID,
				CredentialTenantID:  snapshot.TenantID,
				CredentialChannelID: snapshot.ChannelID,
				SecretEnvelope:      envelope,
				KeyVersion:          stringPointer("v1"),
				CredentialStatus:    "ACTIVE",
			}}, ProviderResolverConfig{Keyring: keyring, HTTP: httpClient})
			if resolverErr != nil {
				t.Fatal(resolverErr)
			}
			executor, resolveErr := resolver.Resolve(context.Background(), snapshot)
			if resolveErr != nil {
				t.Fatalf("Resolve() error = %v", resolveErr)
			}
			switch test.wantType.(type) {
			case *openai.Executor:
				if _, ok := executor.(*openai.Executor); !ok {
					t.Fatalf("executor type = %T, want OpenAI", executor)
				}
			case *gemini.Executor:
				if _, ok := executor.(*gemini.Executor); !ok {
					t.Fatalf("executor type = %T, want Gemini", executor)
				}
			}
		})
	}
}

func TestProviderResolverBuildsCustomTemplateExecutorFromExactCatalogRevision(t *testing.T) {
	t.Parallel()

	var body providertemplate.Value
	if err := json.Unmarshal([]byte(`{"prompt":{"$ref":"request.prompt"}}`), &body); err != nil {
		t.Fatal(err)
	}
	compiled, err := providertemplate.Compile(providertemplate.Definition{
		Revision: "images/v1",
		Protocol: "CUSTOM",
		Capability: providertemplate.Capability{
			Kinds: []media.Kind{media.KindImage},
			Operations: map[media.Operation]providertemplate.OperationCapability{
				media.OperationGenerate: {MaximumInputs: 0},
			},
		},
		Submit: providertemplate.Operation{
			Method: "POST",
			Path:   "/generate/{model}",
			Body:   body,
			Response: providertemplate.ResponseMapping{Outputs: &providertemplate.OutputMapping{
				ItemsPath: "data", DataPath: "value", Encoding: "base64",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := providerbuiltin.NewCatalogWithCustomTemplates(compiled)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := customResolverSnapshot(compiled.Revision())
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte(`{"api_key":"custom-secret","headers":{"X-Provider":"test"}}`), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "https://custom.example.test/api"
	resolver, err := newProviderResolver(providerCredentialQueryStub{row: postgresdb.ResolveProviderCredentialRow{
		ChannelID:           snapshot.ChannelID,
		ChannelTenantID:     snapshot.TenantID,
		Protocol:            "CUSTOM",
		BaseUrl:             &baseURL,
		ChannelStatus:       "ACTIVE",
		CredentialID:        snapshot.CredentialID,
		CredentialTenantID:  snapshot.TenantID,
		CredentialChannelID: snapshot.ChannelID,
		SecretEnvelope:      envelope,
		KeyVersion:          stringPointer("v1"),
		CredentialStatus:    "ACTIVE",
	}}, ProviderResolverConfig{Keyring: keyring, Catalog: catalog})
	if err != nil {
		t.Fatal(err)
	}
	executor, err := resolver.Resolve(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if _, ok := executor.(*providertemplate.Executor); !ok {
		t.Fatalf("executor type = %T, want custom template Executor", executor)
	}
	planner, ok := catalog.ResolveCapabilityPlanner(snapshot.Capability())
	if !ok || planner != compiled {
		t.Fatalf("catalog planner = %T, found=%t", planner, ok)
	}
}

func TestProviderResolverPassesEncryptedRouteConfigToTrustedFactory(t *testing.T) {
	t.Parallel()

	snapshot := trustedResolverSnapshot()
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte(`{"api_key":"route-secret","headers":{"X-Route":"one"},"api_version":"v1beta","poll_path":"/tasks/{id}","poll_method":"GET","cancel_path":"/tasks/{id}/cancel","cancel_method":"POST"}`)
	envelope, err := keyring.Seal("v1", secret, credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "https://route-specific.example.test/api"
	inputResolver := &catalogInputResolverForResolverTest{}
	httpClient, err := httpx.New(httpx.Config{MaxRequestBytes: 1 << 20, MaxResponseBytes: 2 << 20})
	if err != nil {
		t.Fatal(err)
	}
	var received providerbuiltin.ExecutorConfig
	var calls atomic.Int32
	publicProvider := trustedIntegrationProvider{}
	trustedRevision, err := pluginbridge.NewTrustedRevision(pluginbridge.TrustedProviderRegistration{
		Provider: publicProvider,
		NewProvider: func(config providerbuiltin.ExecutorConfig) (publicplugin.Provider, error) {
			received = config
			calls.Add(1)
			return trustedIntegrationProvider{}, nil
		},
		Authenticate: func(apiKey string, headers http.Header) bool {
			return apiKey == "route-secret" && headers.Get("X-Route") == "one"
		},
	})
	if err != nil {
		t.Fatalf("register trusted revision: %v", err)
	}
	catalog, err := providerbuiltin.NewCatalogWithTrustedRevisions(trustedRevision)
	if err != nil {
		t.Fatalf("build catalog: %v", err)
	}
	resolver, err := newProviderResolver(providerCredentialQueryStub{row: postgresdb.ResolveProviderCredentialRow{
		ChannelID:           snapshot.ChannelID,
		ChannelTenantID:     snapshot.TenantID,
		Protocol:            "CUSTOM",
		BaseUrl:             &baseURL,
		ChannelStatus:       "ACTIVE",
		CredentialID:        snapshot.CredentialID,
		CredentialTenantID:  snapshot.TenantID,
		CredentialChannelID: snapshot.ChannelID,
		SecretEnvelope:      envelope,
		KeyVersion:          stringPointer("v1"),
		CredentialStatus:    "ACTIVE",
	}}, ProviderResolverConfig{
		Keyring:        keyring,
		Catalog:        catalog,
		HTTP:           httpClient,
		InputResolver:  inputResolver,
		MaxInputBytes:  111,
		MaxOutputBytes: 222,
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot.AdapterRevision = trustedRevision.AdapterRevision
	executor, err := resolver.Resolve(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if _, ok := executor.(*pluginbridge.Provider); !ok {
		t.Fatalf("executor type = %T, want *pluginbridge.Provider", executor)
	}
	if calls.Load() != 1 {
		t.Fatalf("trusted constructor calls = %d, want 1", calls.Load())
	}
	if received.BaseURL != baseURL || received.APIKey != "route-secret" || received.APIVersion != "v1beta" ||
		received.PollPathTemplate != "/tasks/{id}" || received.PollMethod != "GET" ||
		received.CancelPath != "/tasks/{id}/cancel" || received.CancelMethod != "POST" ||
		received.HTTP != httpClient || received.InputResolver != inputResolver ||
		received.MaxInputBytes != 111 || received.MaxOutputBytes != 222 || received.Headers.Get("X-Route") != "one" {
		t.Fatalf("trusted constructor received config = %+v", received)
	}
}

func TestProviderResolverAdoptsPublishedTemplatesAndRetainsRetiredTemplatesForExistingAttempts(t *testing.T) {
	t.Parallel()

	compiled := testRepositoryTemplate(t, "dynamic-images-v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	templateQueries := &protocolTemplateQueriesStub{rows: []postgresdb.ListProtocolTemplateRevisionsRow{{
		Revision:        compiled.Revision(),
		Protocol:        "CUSTOM",
		AdapterRevision: providertemplate.AdapterRevision,
		Definition:      definition,
		ChecksumSha256:  checksum[:],
		Status:          "PUBLISHED",
	}}}
	catalog, err := providertemplatecatalog.New(providertemplatecatalog.Config{
		RefreshInterval: time.Second,
		RefreshTimeout:  time.Second,
	}, providerbuiltin.DefaultCatalog(), newProtocolTemplateRepository(templateQueries), nil)
	if err != nil {
		t.Fatal(err)
	}

	snapshot := customResolverSnapshot(compiled.Revision())
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte(`{"api_key":"custom-secret"}`), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "https://custom.example.test/api"
	var credentialLookups atomic.Int32
	resolver, err := newProviderResolver(providerCredentialQueryStub{
		calls: &credentialLookups,
		row: postgresdb.ResolveProviderCredentialRow{
			ChannelID:           snapshot.ChannelID,
			ChannelTenantID:     snapshot.TenantID,
			Protocol:            "CUSTOM",
			BaseUrl:             &baseURL,
			ChannelStatus:       "ACTIVE",
			CredentialID:        snapshot.CredentialID,
			CredentialTenantID:  snapshot.TenantID,
			CredentialChannelID: snapshot.ChannelID,
			SecretEnvelope:      envelope,
			KeyVersion:          stringPointer("v1"),
			CredentialStatus:    "ACTIVE",
		},
	}, ProviderResolverConfig{Keyring: keyring, Catalog: catalog})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := resolver.Resolve(context.Background(), snapshot); !errors.Is(err, provider.ErrExecutorUnavailable) {
		t.Fatalf("Resolve() before catalog refresh error = %v, want unavailable", err)
	}
	if credentialLookups.Load() != 0 {
		t.Fatalf("credential lookups before catalog refresh = %d, want zero", credentialLookups.Load())
	}

	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() published catalog error = %v", err)
	}
	executor, err := resolver.Resolve(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("Resolve() after catalog refresh error = %v", err)
	}
	if _, ok := executor.(*providertemplate.Executor); !ok {
		t.Fatalf("executor type after catalog refresh = %T, want custom template Executor", executor)
	}
	if credentialLookups.Load() != 1 {
		t.Fatalf("credential lookups after published refresh = %d, want one", credentialLookups.Load())
	}

	// Runtime loading intentionally retains retired revisions so a frozen Attempt
	// can still Poll, Cancel, or Reconcile without borrowing a newer Template.
	templateQueries.rows[0].Status = "RETIRED"
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() retired catalog error = %v", err)
	}
	for _, purpose := range []provider.ResolutionPurpose{
		provider.ResolutionPoll,
		provider.ResolutionCancel,
		provider.ResolutionReconcile,
	} {
		executor, err := resolver.ResolveFor(context.Background(), provider.ResolutionRequest{
			Purpose:   purpose,
			Execution: snapshot,
		})
		if err != nil {
			t.Fatalf("%s ResolveFor() after retirement error = %v", purpose, err)
		}
		if _, ok := executor.(*providertemplate.Executor); !ok {
			t.Fatalf("%s executor type after retirement = %T, want custom template Executor", purpose, executor)
		}
	}
	if credentialLookups.Load() != 4 {
		t.Fatalf("credential lookups after retired recovery operations = %d, want four", credentialLookups.Load())
	}
}

func TestProviderResolverRejectsUnknownCustomTemplateBeforeCredentialLookup(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	resolver, err := newProviderResolver(providerCredentialQueryStub{calls: &calls}, ProviderResolverConfig{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := customResolverSnapshot("missing/v1")
	if _, err := resolver.Resolve(context.Background(), snapshot); !errors.Is(err, provider.ErrExecutorUnavailable) {
		t.Fatalf("Resolve() error = %v, want unavailable", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("credential lookups = %d, want zero", calls.Load())
	}
}

func TestProviderResolverFailsClosedForMissingKeyIdentityAndDisabledCredential(t *testing.T) {
	t.Parallel()

	snapshot := resolverSnapshot("OPENAI")
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte("secret"), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseRow := postgresdb.ResolveProviderCredentialRow{
		ChannelID:           snapshot.ChannelID,
		ChannelTenantID:     snapshot.TenantID,
		Protocol:            "OPENAI",
		ChannelStatus:       "ACTIVE",
		CredentialID:        snapshot.CredentialID,
		CredentialTenantID:  snapshot.TenantID,
		CredentialChannelID: snapshot.ChannelID,
		SecretEnvelope:      envelope,
		KeyVersion:          stringPointer("v1"),
		CredentialStatus:    "ACTIVE",
	}

	withoutKey, err := newProviderResolver(providerCredentialQueryStub{row: baseRow}, ProviderResolverConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutKey.Resolve(context.Background(), snapshot); !errors.Is(err, provider.ErrExecutorUnavailable) {
		t.Fatalf("missing key error = %v", err)
	}

	tests := []struct {
		name string
		row  postgresdb.ResolveProviderCredentialRow
		want string
	}{
		{name: "tenant mismatch", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			row.ChannelTenantID = "other-tenant"
			return row
		}(), want: "tenant"},
		{name: "disabled channel", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			row.ChannelStatus = "DISABLED"
			return row
		}(), want: "disabled"},
		{name: "wrong associated data", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			other, sealErr := keyring.Seal("v1", []byte("secret"), []byte("other"))
			if sealErr != nil {
				t.Fatalf("seal test row: %v", sealErr)
			}
			row.SecretEnvelope = other
			return row
		}(), want: "secret"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			resolver, err := newProviderResolver(providerCredentialQueryStub{row: test.row}, ProviderResolverConfig{Keyring: keyring})
			if err != nil {
				t.Fatal(err)
			}
			_, err = resolver.Resolve(context.Background(), snapshot)
			if !errors.Is(err, provider.ErrExecutorUnavailable) || err.Error() == "" {
				t.Fatalf("Resolve() error = %v, want unavailable", err)
			}
			// The public error may identify the failure class, but it must not
			// include the actual credential value.
			if strings.Contains(err.Error(), "secret") && strings.Contains(err.Error(), "0123456789abcdef") {
				t.Fatal("resolver error leaked credential material")
			}
		})
	}
}

func TestProviderResolverRejectsUnknownRevisionBeforeCredentialLookup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		snapshot provider.ExecutionSnapshot
	}{
		{name: "unknown adapter", snapshot: func() provider.ExecutionSnapshot {
			snapshot := resolverSnapshot("OPENAI")
			snapshot.AdapterRevision = "openai-images-v2"
			return snapshot
		}()},
		{name: "unexpected built-in template", snapshot: func() provider.ExecutionSnapshot {
			snapshot := resolverSnapshot("OPENAI")
			snapshot.TemplateRevision = "template/v1"
			return snapshot
		}()},
		{name: "cross-protocol revision", snapshot: func() provider.ExecutionSnapshot {
			snapshot := resolverSnapshot("GEMINI")
			snapshot.AdapterRevision = openai.AdapterRevision
			return snapshot
		}()},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			resolver, err := newProviderResolver(providerCredentialQueryStub{calls: &calls}, ProviderResolverConfig{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = resolver.Resolve(context.Background(), test.snapshot)
			if !errors.Is(err, provider.ErrExecutorUnavailable) {
				t.Fatalf("Resolve() error = %v, want unavailable", err)
			}
			if calls.Load() != 0 {
				t.Fatalf("credential lookups = %d, want zero", calls.Load())
			}
		})
	}
}

func TestProviderResolverAllowsDisabledCredentialOnlyForExistingAttemptOperations(t *testing.T) {
	t.Parallel()

	snapshot := resolverSnapshot("OPENAI")
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte("secret"), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseRow := postgresdb.ResolveProviderCredentialRow{
		ChannelID:           snapshot.ChannelID,
		ChannelTenantID:     snapshot.TenantID,
		Protocol:            "OPENAI",
		ChannelStatus:       "ACTIVE",
		CredentialID:        snapshot.CredentialID,
		CredentialTenantID:  snapshot.TenantID,
		CredentialChannelID: snapshot.ChannelID,
		SecretEnvelope:      envelope,
		KeyVersion:          stringPointer("v1"),
		CredentialStatus:    "ACTIVE",
	}

	rows := []struct {
		name string
		row  postgresdb.ResolveProviderCredentialRow
	}{
		{name: "disabled channel", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			row.ChannelStatus = "DISABLED"
			return row
		}()},
		{name: "disabled credential", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			row.CredentialStatus = "DISABLED"
			return row
		}()},
		{name: "disabled channel and credential", row: func() postgresdb.ResolveProviderCredentialRow {
			row := baseRow
			row.ChannelStatus = "DISABLED"
			row.CredentialStatus = "DISABLED"
			return row
		}()},
	}
	for _, rowTest := range rows {
		rowTest := rowTest
		t.Run(rowTest.name, func(t *testing.T) {
			t.Parallel()
			resolver, resolverErr := newProviderResolver(providerCredentialQueryStub{row: rowTest.row}, ProviderResolverConfig{Keyring: keyring})
			if resolverErr != nil {
				t.Fatal(resolverErr)
			}
			if _, resolveErr := resolver.Resolve(context.Background(), snapshot); !errors.Is(resolveErr, provider.ErrExecutorUnavailable) {
				t.Fatalf("legacy Submit Resolve() error = %v, want unavailable", resolveErr)
			}
			if _, resolveErr := resolver.ResolveFor(context.Background(), provider.ResolutionRequest{
				Purpose:   provider.ResolutionSubmit,
				Execution: snapshot,
			}); !errors.Is(resolveErr, provider.ErrExecutorUnavailable) {
				t.Fatalf("Submit ResolveFor() error = %v, want unavailable", resolveErr)
			}
			for _, purpose := range []provider.ResolutionPurpose{
				provider.ResolutionPoll,
				provider.ResolutionCancel,
				provider.ResolutionReconcile,
			} {
				executor, resolveErr := resolver.ResolveFor(context.Background(), provider.ResolutionRequest{
					Purpose:   purpose,
					Execution: snapshot,
				})
				if resolveErr != nil {
					t.Fatalf("%s ResolveFor() error = %v", purpose, resolveErr)
				}
				if _, ok := executor.(*openai.Executor); !ok {
					t.Fatalf("%s executor type = %T, want OpenAI", purpose, executor)
				}
			}
		})
	}
}

func TestProviderResolverExistingOperationStillFailsClosedForInvalidStatus(t *testing.T) {
	t.Parallel()

	snapshot := resolverSnapshot("OPENAI")
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte("secret"), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := newProviderResolver(providerCredentialQueryStub{row: postgresdb.ResolveProviderCredentialRow{
		ChannelID:           snapshot.ChannelID,
		ChannelTenantID:     snapshot.TenantID,
		Protocol:            "OPENAI",
		ChannelStatus:       "DELETED",
		CredentialID:        snapshot.CredentialID,
		CredentialTenantID:  snapshot.TenantID,
		CredentialChannelID: snapshot.ChannelID,
		SecretEnvelope:      envelope,
		KeyVersion:          stringPointer("v1"),
		CredentialStatus:    "ACTIVE",
	}}, ProviderResolverConfig{Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.ResolveFor(context.Background(), provider.ResolutionRequest{
		Purpose:   provider.ResolutionPoll,
		Execution: snapshot,
	})
	if !errors.Is(err, provider.ErrExecutorUnavailable) {
		t.Fatalf("ResolveFor() error = %v, want unavailable", err)
	}
}

func TestProviderResolverExistingOperationStillRequiresCredentialRecord(t *testing.T) {
	t.Parallel()

	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := newProviderResolver(providerCredentialQueryStub{err: pgx.ErrNoRows}, ProviderResolverConfig{Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.ResolveFor(context.Background(), provider.ResolutionRequest{
		Purpose:   provider.ResolutionReconcile,
		Execution: resolverSnapshot("OPENAI"),
	})
	if !errors.Is(err, provider.ErrExecutorUnavailable) {
		t.Fatalf("ResolveFor() error = %v, want unavailable", err)
	}
}

func TestParseCredentialMaterialSupportsHeadersAndRejectsHeaderInjection(t *testing.T) {
	t.Parallel()

	material, err := parseCredentialMaterial([]byte(`{"api_key":"key","headers":{"X-Relay":"enabled"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if material.APIKey != "key" || material.Headers.Get("X-Relay") != "enabled" {
		t.Fatalf("material = %+v", material)
	}
	if _, err := parseCredentialMaterial([]byte(`{"headers":{"X-Bad":"line\nvalue"}}`)); err == nil {
		t.Fatal("header newline was accepted")
	}
	for _, name := range []string{
		"Host", "Content-Length", "Transfer-Encoding", "Connection", "Keep-Alive",
		"Proxy-Authenticate", "Proxy-Authorization", "TE", "Trailer", "Upgrade",
		"Proxy-Connection", "Idempotency-Key", "Content-Type", "Accept",
	} {
		name := name
		t.Run("reserved "+name, func(t *testing.T) {
			if _, err := parseCredentialMaterial([]byte(`{"headers":{"` + name + `":"value"}}`)); err == nil {
				t.Fatalf("reserved header %q was accepted", name)
			}
		})
	}
	for _, name := range []string{"bad name", "Bad:Name", "Bad\\tName", "Bad\\x00Name"} {
		name := name
		t.Run("invalid "+name, func(t *testing.T) {
			payload := []byte(`{"headers":{"` + name + `":"value"}}`)
			if _, err := parseCredentialMaterial(payload); err == nil {
				t.Fatalf("invalid header name %q was accepted", name)
			}
		})
	}
}

func resolverSnapshot(protocol string) provider.ExecutionSnapshot {
	adapterRevision := openai.AdapterRevision
	if protocol == "GEMINI" {
		adapterRevision = gemini.AdapterRevision
	}
	return provider.ExecutionSnapshot{
		TenantID:               "01ARZ3NDEKTSV4RRFFQ69G5FAU",
		JobID:                  "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		AttemptID:              "01ARZ3NDEKTSV4RRFFQ69G5FAW",
		Protocol:               protocol,
		ChannelID:              "01ARZ3NDEKTSV4RRFFQ69FAX",
		CredentialID:           "01ARZ3NDEKTSV4RRFFQ69FAY",
		UpstreamModelID:        "image-model",
		AdapterRevision:        adapterRevision,
		ProviderIdempotencyKey: "m2a-attempt-01ARZ3NDEKTSV4RRFFQ69G5FAW",
		Request: media.Request{
			RequestID:     "01ARZ3NDEKTSV4RRFFQ69FAZ",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-model",
			Prompt:        "draw",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}

func customResolverSnapshot(templateRevision string) provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		TenantID:               "01ARZ3NDEKTSV4RRFFQ69G5FAU",
		JobID:                  "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		AttemptID:              "01ARZ3NDEKTSV4RRFFQ69FGA",
		Protocol:               "CUSTOM",
		ChannelID:              "01ARZ3NDEKTSV4RRFFQ69FGX",
		CredentialID:           "01ARZ3NDEKTSV4RRFFQ69FGY",
		UpstreamModelID:        "image-model",
		AdapterRevision:        providertemplate.AdapterRevision,
		TemplateRevision:       templateRevision,
		ProviderIdempotencyKey: "m2a-attempt-01ARZ3NDEKTSV4RRFFQ69G5FAW",
		Request: media.Request{
			RequestID:     "01ARZ3NDEKTSV4RRFFQ69FGZ",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-model",
			Prompt:        "draw",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}

func trustedResolverSnapshot() provider.ExecutionSnapshot {
	snapshot := resolverSnapshot("OPENAI")
	snapshot.Protocol = "CUSTOM"
	snapshot.AdapterRevision = ""
	snapshot.TemplateRevision = ""
	return snapshot
}

type catalogInputResolverForResolverTest struct{}

func (*catalogInputResolverForResolverTest) Open(context.Context, provider.ExecutionSnapshot, media.ArtifactReference) (provider.Input, error) {
	return provider.Input{}, nil
}

func stringPointer(value string) *string { return &value }
