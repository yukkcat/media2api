package postgres

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresChannelKeyReplacementIsAtomicAndPreservesOldEnvelope(t *testing.T) {
	f := newIntegrationFixture(t)
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID, oldID := ulid.Make().String(), ulid.Make().String()
	channel := controlplane.ChannelCreate{TenantID: f.tenantID, Name: "channel", Protocol: "OPENAI", Status: "ACTIVE", MaxRemoteOperations: 32}
	key := controlplane.CredentialCreate{TenantID: f.tenantID, ChannelID: channelID, Name: "primary", Status: "ACTIVE", KeyVersion: "v1", Priority: 2, Weight: 3}
	oldEnvelope := []byte("old-encrypted-envelope")
	if _, err := r.CreateChannelWithCredential(ctx, channel, channelID, key, oldID, oldEnvelope); err != nil {
		t.Fatal(err)
	}
	name := "updated"
	request := controlplane.ChannelConfigUpdate{TenantID: f.tenantID, ChannelID: channelID, ExpectedVersion: 1, Name: &name, Actor: "test"}
	change := controlplane.SealedChannelCredential{ID: ulid.Make().String(), Envelope: []byte("new-encrypted-envelope"), KeyVersion: "v1", ReplacesCredentialID: oldID, ExpectedVersion: 1}
	// Failure of the new insert must roll back the old Key disable and channel edit.
	duplicate := change
	duplicate.ID = oldID
	if _, err := r.UpdateChannelWithCredential(ctx, request, duplicate); err == nil {
		t.Fatal("accepted duplicate identity")
	}
	var status, savedName string
	var version int64
	if err := f.pool.QueryRow(ctx, `SELECT c.name,c.config_version,k.status FROM channels c JOIN provider_credentials k ON k.channel_id=c.id WHERE k.id=$1`, oldID).Scan(&savedName, &version, &status); err != nil {
		t.Fatal(err)
	}
	if savedName != "channel" || version != 1 || status != "ACTIVE" {
		t.Fatal("partial replacement survived rollback")
	}
	updated, err := r.UpdateChannelWithCredential(ctx, request, change)
	if err != nil || updated.ConfigVersion != 2 || updated.Name != name {
		t.Fatalf("replacement: %v", err)
	}
	var envelope []byte
	if err := f.pool.QueryRow(ctx, `SELECT status,secret_envelope,config_version FROM provider_credentials WHERE id=$1`, oldID).Scan(&status, &envelope, &version); err != nil {
		t.Fatal(err)
	}
	if status != "DISABLED" || version != 2 || !bytes.Equal(envelope, oldEnvelope) {
		t.Fatal("old task credential was not preserved")
	}
	var priority, weight int
	if err := f.pool.QueryRow(ctx, `SELECT status,priority,weight FROM provider_credentials WHERE id=$1`, change.ID).Scan(&status, &priority, &weight); err != nil {
		t.Fatal(err)
	}
	if status != "ACTIVE" || priority != 0 || weight != 1 || updated.MaxRemoteOperations != 32 {
		t.Fatal("replacement changed channel capacity or current credential identity")
	}
	if _, err := r.UpdateChannelWithCredential(ctx, request, change); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("stale retry: %v", err)
	}
	request.ExpectedVersion = 2
	if _, err := r.UpdateChannelWithCredential(ctx, request, change); !errors.Is(err, controlplane.ErrCredentialVersionConflict) {
		t.Fatalf("stale credential: %v", err)
	}
	key.Name = "second"
	if _, err := r.CreateCredential(ctx, key, ulid.Make().String(), []byte("second-envelope")); !errors.Is(err, controlplane.ErrCredentialConflict) {
		t.Fatalf("second active Key error = %v, want conflict", err)
	}
	change.ReplacesCredentialID, change.ExpectedVersion, change.ID = change.ID, 1, ulid.Make().String()
	if _, err := r.UpdateChannelWithCredential(ctx, request, change); err != nil {
		t.Fatalf("failed legacy create must not block valid replacement: %v", err)
	}
}

func TestPostgresChannelKeyCreationSerializesConcurrentSaves(t *testing.T) {
	f := newIntegrationFixture(t)
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID := ulid.Make().String()
	if _, err := r.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "empty", Protocol: "OPENAI", Status: "ACTIVE", MaxRemoteOperations: 32}, channelID); err != nil {
		t.Fatal(err)
	}
	request := controlplane.ChannelConfigUpdate{TenantID: f.tenantID, ChannelID: channelID, ExpectedVersion: 1, Actor: "test"}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := r.UpdateChannelWithCredential(ctx, request, controlplane.SealedChannelCredential{ID: ulid.Make().String(), KeyVersion: "v1", Envelope: []byte("test-envelope")})
			results <- err
		}()
	}
	success, conflict := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			success++
		} else if errors.Is(err, controlplane.ErrChannelVersionConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("concurrent saves were not serialized")
	}
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM provider_credentials WHERE channel_id=$1 AND status='ACTIVE'`, channelID).Scan(&count); err != nil || count != 1 {
		t.Fatal("unexpected active Key count")
	}
}
