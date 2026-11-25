package postgres

import (
	"context"
	"testing"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresGetChannelsRuntimeConfigsAreTenantScopedAndBounded(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatalf("NewOperatorRepository() error = %v", err)
	}
	otherTenantID := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'Other Runtime Tenant')`, otherTenantID); err != nil {
		t.Fatalf("seed other Tenant: %v", err)
	}
	channelIDs := []string{ulid.Make().String(), ulid.Make().String(), ulid.Make().String(), ulid.Make().String()}
	for index, channelID := range channelIDs[:3] {
		tenantID := fixture.tenantID
		if index == 2 {
			tenantID = otherTenantID
		}
		_, err := repository.CreateChannel(ctx, controlplane.ChannelCreate{
			TenantID: tenantID, Name: "Runtime test", Protocol: "FAKE", Status: "ACTIVE", MaxRemoteOperations: index + 7,
		}, channelID)
		if err != nil {
			t.Fatalf("seed Channel: %v", err)
		}
	}
	channels, err := repository.GetChannels(ctx, fixture.tenantID, channelIDs)
	if err != nil || len(channels) != 2 {
		t.Fatalf("GetChannels() = %+v, %v; want only this tenant's two Channels", channels, err)
	}
	want := map[string]int{channelIDs[0]: 7, channelIDs[1]: 8}
	for _, channel := range channels {
		limit, exists := want[channel.ID]
		if !exists || channel.TenantID != fixture.tenantID || channel.MaxRemoteOperations != limit {
			t.Fatalf("unexpected runtime Channel = %+v", channel)
		}
		if channel.Name != "" || channel.Protocol != "" || channel.BaseURL != nil || channel.Status != "" || !channel.CreatedAt.IsZero() {
			t.Fatalf("runtime read returned unrelated configuration: %+v", channel)
		}
	}
	channels, err = repository.GetChannels(ctx, fixture.tenantID, channelIDs[2:])
	if err != nil || len(channels) != 0 {
		t.Fatalf("GetChannels(other tenant and missing) = %+v, %v; want empty", channels, err)
	}
	for len(channelIDs) < 100 {
		channelIDs = append(channelIDs, ulid.Make().String())
	}
	channels, err = repository.GetChannels(ctx, fixture.tenantID, channelIDs)
	if err != nil || len(channels) != 2 {
		t.Fatalf("GetChannels(100 IDs) = %+v, %v", channels, err)
	}
}
