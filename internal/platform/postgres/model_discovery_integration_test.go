package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/provider/modeldiscovery"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

func TestPostgresModelDiscoveryReadsScopedCredentialWithoutExecutionWrites(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-provider-secret" {
			t.Errorf("unexpected model discovery request")
		}
		if _, err := fmt.Fprint(w, `{"data":[{"id":"fixture-image"}]}`); err != nil {
			t.Errorf("write test response: %v", err)
		}
	}))
	defer upstream.Close()
	baseURL := upstream.URL + "/v1"
	channelID, credentialID := ulid.Make().String(), ulid.Make().String()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "discovery", Protocol: "OPENAI", BaseURL: &baseURL, Status: "ACTIVE", MaxRemoteOperations: 2}, channelID); err != nil {
		t.Fatal(err)
	}
	keyring, err := secrets.NewSingleKeyring("v1", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := keyring.Seal("v1", []byte("fixture-provider-secret"), credentialAssociatedData(fixture.tenantID, channelID, credentialID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateCredential(ctx, controlplane.CredentialCreate{TenantID: fixture.tenantID, ChannelID: channelID, Name: "saved", KeyVersion: "v1", Status: "ACTIVE", Weight: 1}, credentialID, envelope); err != nil {
		t.Fatal(err)
	}
	resolver, err := NewModelDiscoveryResolver(fixture.pool, ProviderResolverConfig{Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	client, err := modeldiscovery.New(modeldiscovery.Config{Egress: egress.NewFactory(egress.Selector{Direct: true})})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewModelDiscoveryManager(resolver, client)
	if err != nil {
		t.Fatal(err)
	}
	request := controlplane.ModelDiscoveryRequest{TenantID: fixture.tenantID, ChannelID: channelID, CredentialID: credentialID}
	counts := func() [3]int64 {
		var counts [3]int64
		if err := fixture.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM jobs),(SELECT count(*) FROM attempts),(SELECT count(*) FROM model_revisions)`).Scan(&counts[0], &counts[1], &counts[2]); err != nil {
			t.Fatal(err)
		}
		return counts
	}
	before := counts()
	result, err := manager.DiscoverModels(ctx, request)
	if err != nil || len(result.Models) != 1 || result.Models[0].ID != "fixture-image" || requests.Load() != 1 {
		t.Fatalf("result=%+v request count=%d error=%v", result, requests.Load(), err)
	}
	if after := counts(); after != before {
		t.Fatalf("discovery wrote execution/configuration facts before=%v after=%v", before, after)
	}
	foreign := request
	foreign.TenantID = ulid.Make().String()
	if _, err := manager.DiscoverModels(ctx, foreign); !errors.Is(err, controlplane.ErrCredentialNotFound) {
		t.Fatalf("foreign tenant error=%v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `UPDATE provider_credentials SET status='DISABLED' WHERE id=$1`, credentialID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.DiscoverModels(ctx, request); !errors.Is(err, controlplane.ErrModelDiscoveryDisabled) {
		t.Fatalf("disabled credential error=%v", err)
	}
	if requests.Load() != 1 {
		t.Fatal("unauthorized or disabled credential caused network I/O")
	}
}
