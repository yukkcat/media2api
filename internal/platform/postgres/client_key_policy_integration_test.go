package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestClientKeyUnlimitedAdmissionAndAtomicPolicy(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	const count = 1000
	var wg sync.WaitGroup
	results := make(chan error, count)
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.module.CreateJob(ctx, f.client, integrationCommand(fmt.Sprintf("unlimited-%03d", i), "test image"))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	var pending int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE terminal_at IS NULL`).Scan(&pending); err != nil || pending != count {
		t.Fatalf("pending=%d err=%v", pending, err)
	}
	repository, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := databaseID(f.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	var modelID string
	if err := f.pool.QueryRow(ctx, `SELECT public_model_id FROM client_key_model_grants WHERE tenant_id=$1 AND client_key_id=$2`, f.tenantID, keyID).Scan(&modelID); err != nil {
		t.Fatal(err)
	}
	update := controlplane.ClientKeyPolicyUpdate{TenantID: f.tenantID, ClientKeyID: keyID, ExpectedVersion: 1, ProtocolMode: "SELECTED", AllowedProtocols: []string{"TEST", "OPENAI"}, AllowedPublicModelIDs: []string{modelID}}
	record, err := repository.SetClientKeyPolicy(ctx, update)
	if err != nil || record.ConfigVersion != 2 {
		t.Fatalf("set protocol policy: %+v %v", record, err)
	}
	if _, err := f.module.CreateJob(ctx, f.client, integrationCommand("after-policy-change", "test image")); err != nil {
		t.Fatal(err)
	}
	update.ExpectedVersion = 2
	update.AllowedPublicModelIDs = []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV"}
	_, err = repository.SetClientKeyPolicy(ctx, update)
	if !errors.Is(err, controlplane.ErrClientKeyModelNotFound) {
		t.Fatalf("missing model: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT config_version FROM client_keys WHERE tenant_id=$1 AND id=$2`, f.tenantID, keyID).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("failed grant write changed policy version: %d %v", pending, err)
	}
	update.AllowedPublicModelIDs = []string{modelID}
	update.ProtocolMode, update.AllowedProtocols = "ALL", []string{}
	record, err = repository.SetClientKeyPolicy(ctx, update)
	if err != nil || record.ConfigVersion != 3 {
		t.Fatalf("restore all formats: %+v %v", record, err)
	}
	if _, err := f.module.CreateJob(ctx, f.client, integrationCommand("unlimited-restored", "test image")); err != nil {
		t.Fatal(err)
	}
}
