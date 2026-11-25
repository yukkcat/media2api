package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

func TestModelDiscoveryResolverScopesSavedSecretsAndStatus(t *testing.T) {
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	request := controlplane.ModelDiscoveryRequest{TenantID: "tenant", ChannelID: "channel", CredentialID: "credential"}
	envelope, err := keyring.Seal("v1", []byte(`{"api_key":"saved-key","headers":{"X-Project":"project"},"api_version":"v1beta"}`), credentialAssociatedData(request.TenantID, request.ChannelID, request.CredentialID))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "https://saved.example"
	valid := postgresdb.ResolveProviderCredentialRow{ChannelID: request.ChannelID, ChannelTenantID: request.TenantID, Protocol: "GEMINI", BaseUrl: &baseURL, ChannelStatus: "ACTIVE", CredentialID: request.CredentialID, CredentialTenantID: request.TenantID, CredentialChannelID: request.ChannelID, SecretEnvelope: envelope, KeyVersion: stringPointer("v1"), CredentialStatus: "ACTIVE"}
	for _, test := range []struct {
		name     string
		change   func(*postgresdb.ResolveProviderCredentialRow)
		queryErr error
		want     error
	}{
		{name: "valid"},
		{name: "foreign tenant", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.CredentialTenantID = "foreign" }, want: controlplane.ErrCredentialNotFound},
		{name: "foreign channel", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.CredentialChannelID = "foreign" }, want: controlplane.ErrCredentialNotFound},
		{name: "disabled channel", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.ChannelStatus = "DISABLED" }, want: controlplane.ErrModelDiscoveryDisabled},
		{name: "disabled credential", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.CredentialStatus = "DISABLED" }, want: controlplane.ErrModelDiscoveryDisabled},
		{name: "custom unsupported", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.Protocol = "CUSTOM" }, want: controlplane.ErrModelDiscoveryUnsupported},
		{name: "no key version", change: func(row *postgresdb.ResolveProviderCredentialRow) { row.KeyVersion = nil }, want: controlplane.ErrModelDiscoveryUnavailable},
		{name: "not found", queryErr: pgx.ErrNoRows, want: controlplane.ErrCredentialNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := valid
			if test.change != nil {
				test.change(&row)
			}
			resolver, err := newModelDiscoveryResolver(providerCredentialQueryStub{row: row, err: test.queryErr}, ProviderResolverConfig{Keyring: keyring})
			if err != nil {
				t.Fatal(err)
			}
			target, err := resolver.ResolveModelDiscovery(context.Background(), request)
			if !errors.Is(err, test.want) {
				t.Fatalf("error=%v want=%v", err, test.want)
			}
			if err == nil && (target.BaseURL != baseURL || target.APIKey != "saved-key" || target.Headers.Get("X-Project") != "project" || target.APIVersion != "v1beta") {
				t.Fatal("saved credential configuration not preserved")
			}
		})
	}
}

func TestModelDiscoveryResolverMatchesGenerationAPIVersionPrecedence(t *testing.T) {
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name           string
		secret         string
		serviceVersion string
		wantVersion    string
	}{
		{name: "adapter default", secret: "fixture-key"},
		{name: "service default", secret: "fixture-key", serviceVersion: "v1", wantVersion: "v1"},
		{name: "normalized service default", secret: "fixture-key", serviceVersion: " /v1alpha/ ", wantVersion: "v1alpha"},
		{name: "empty credential version", secret: `{"api_key":"fixture-key","api_version":""}`, serviceVersion: "v1", wantVersion: "v1"},
		{name: "credential overrides service", secret: `{"api_key":"fixture-key","api_version":"v1beta"}`, serviceVersion: "v1", wantVersion: "v1beta"},
		{name: "credential without service default", secret: `{"api_key":"fixture-key","api_version":"v1alpha"}`, wantVersion: "v1alpha"},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := resolverSnapshot("GEMINI")
			envelope, err := keyring.Seal("v1", []byte(test.secret), credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID))
			if err != nil {
				t.Fatal(err)
			}
			queries := providerCredentialQueryStub{row: postgresdb.ResolveProviderCredentialRow{
				ChannelID: snapshot.ChannelID, ChannelTenantID: snapshot.TenantID, Protocol: "GEMINI", ChannelStatus: "ACTIVE",
				CredentialID: snapshot.CredentialID, CredentialTenantID: snapshot.TenantID, CredentialChannelID: snapshot.ChannelID,
				SecretEnvelope: envelope, KeyVersion: stringPointer("v1"), CredentialStatus: "ACTIVE",
			}}
			var generationVersion string
			config := ProviderResolverConfig{
				Keyring: keyring, GeminiAPIVersion: test.serviceVersion,
				Catalog: discoveryAPIVersionCatalog{RevisionCatalog: providerbuiltin.DefaultCatalog(), received: &generationVersion},
			}
			discovery, err := newModelDiscoveryResolver(queries, config)
			if err != nil {
				t.Fatal(err)
			}
			target, err := discovery.ResolveModelDiscovery(context.Background(), controlplane.ModelDiscoveryRequest{TenantID: snapshot.TenantID, ChannelID: snapshot.ChannelID, CredentialID: snapshot.CredentialID})
			if err != nil {
				t.Fatal(err)
			}
			generation, err := newProviderResolver(queries, config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := generation.Resolve(context.Background(), snapshot); err != nil {
				t.Fatal(err)
			}
			if target.APIVersion != test.wantVersion || generationVersion != test.wantVersion {
				t.Fatalf("discovery version = %q, generation version = %q; want %q", target.APIVersion, generationVersion, test.wantVersion)
			}
		})
	}
}

// Capture the real provider factory's input without submitting a request.
type discoveryAPIVersionCatalog struct {
	providerbuiltin.RevisionCatalog
	received *string
}

func (catalog discoveryAPIVersionCatalog) Resolve(snapshot provider.ExecutionSnapshot) (providerbuiltin.Revision, bool) {
	revision, found := catalog.RevisionCatalog.Resolve(snapshot)
	if !found {
		return revision, false
	}
	factory := revision.Factory
	revision.Factory = func(config providerbuiltin.ExecutorConfig) (provider.Executor, error) {
		*catalog.received = config.APIVersion
		return factory(config)
	}
	return revision, true
}
