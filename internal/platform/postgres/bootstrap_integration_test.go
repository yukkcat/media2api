package postgres

import (
	"context"
	"sync"
	"testing"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
)

func TestPostgresBootstrapIsConcurrentIdempotentAndCreatesNoModels(t *testing.T) {
	fixture := newIntegrationFixture(t)
	bootstrapper, err := NewBootstrapper(fixture.pool, idgen.NewULIDGenerator(clock.System{}))
	if err != nil {
		t.Fatalf("NewBootstrapper() error = %v", err)
	}
	config := DefaultBootstrapConfig()
	config.ProfileName = "integration"
	const calls = 20
	start := make(chan struct{})
	results := make(chan BootstrapResult, calls)
	errorsChannel := make(chan error, calls)
	var workers sync.WaitGroup
	workers.Add(calls)
	for range calls {
		go func() {
			defer workers.Done()
			<-start
			result, err := bootstrapper.Run(context.Background(), config)
			if err != nil {
				errorsChannel <- err
				return
			}
			results <- result
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	close(errorsChannel)
	for err := range errorsChannel {
		t.Errorf("Bootstrapper.Run() error = %v", err)
	}

	var canonical BootstrapResult
	created := 0
	for result := range results {
		if canonical.TenantID == "" {
			canonical = result
		}
		if result.Created {
			created++
			canonical = result
		}
		if result.TenantID != canonical.TenantID || result.ProfileName != canonical.ProfileName {
			t.Errorf("Bootstrap identities differ: %+v and %+v", result, canonical)
		}
	}
	if created != 1 {
		t.Fatalf("created results = %d, want 1", created)
	}

	// Configuration applies only to a new profile; reopening it returns the
	// existing access identities without replacing configuration or credentials.
	changed := config
	changed.TenantName = "Another display name"
	replay, err := bootstrapper.Run(context.Background(), changed)
	if err != nil || replay.Created || replay.TenantID != canonical.TenantID {
		t.Fatalf("reopen existing profile = %+v, error = %v", replay, err)
	}

	tenantRaw, err := databaseID(canonical.TenantID, idPrefixTenant)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"public_models", "model_revisions", "client_key_model_grants"} {
		var count int
		if err := fixture.pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table+" WHERE tenant_id = $1", tenantRaw).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("Bootstrap created %d rows in %s", count, table)
		}
	}
}
