package postgres

import (
	"bytes"
	"context"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresChannelSetupIsAtomic(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID, credentialID := ulid.Make().String(), ulid.Make().String()
	channel := controlplane.ChannelCreate{TenantID: fixture.tenantID, Name: "complete setup", Protocol: "OPENAI", Status: "ACTIVE", MaxRemoteOperations: 12}
	credential := controlplane.CredentialCreate{TenantID: fixture.tenantID, ChannelID: channelID, Name: "first key", KeyVersion: "v1", Status: "ACTIVE", Weight: 1}
	envelope := []byte("already-encrypted-envelope")
	if record, err := repository.CreateChannelWithCredential(ctx, channel, channelID, credential, credentialID, envelope); err != nil || record.ID != channelID {
		t.Fatalf("setup: %v", err)
	}
	var stored []byte
	if err := fixture.pool.QueryRow(ctx, `SELECT secret_envelope FROM provider_credentials WHERE id=$1 AND channel_id=$2 AND tenant_id=$3`, credentialID, channelID, fixture.tenantID).Scan(&stored); err != nil || !bytes.Equal(stored, envelope) {
		t.Fatalf("sealed credential: %v", err)
	}
	// A conflict in the second insert must roll back the first insert too.
	failedID := ulid.Make().String()
	channel.Name = "must roll back"
	credential.ChannelID = failedID
	if _, err := repository.CreateChannelWithCredential(ctx, channel, failedID, credential, credentialID, envelope); err == nil {
		t.Fatal("expected duplicate credential failure")
	}
	var count int
	if err := fixture.pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE id=$1`, failedID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial channel survived: %d %v", count, err)
	}
	credential.TenantID = ulid.Make().String()
	if _, err := repository.CreateChannelWithCredential(ctx, channel, ulid.Make().String(), credential, ulid.Make().String(), envelope); err == nil {
		t.Fatal("accepted mismatched credential ownership")
	}
}
