package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func validProviderStatusUpdate() CredentialStatusUpdate {
	return CredentialStatusUpdate{TenantID: "ten_" + testProviderConfigTenantRaw, ChannelID: "chn_" + testProviderConfigChannelRaw,
		CredentialID: "cred_" + testProviderConfigCredentialRaw, Status: "DISABLED", ExpectedVersion: 7, Actor: "operator", Reason: "investigate upstream"}
}

func channelStatusRequest(request CredentialStatusUpdate) ChannelStatusUpdate {
	return ChannelStatusUpdate{TenantID: request.TenantID, ChannelID: request.ChannelID, Status: request.Status,
		ExpectedVersion: request.ExpectedVersion, Actor: request.Actor, Reason: request.Reason}
}

func TestProviderStatusManagerValidatesBeforePersistence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*CredentialStatusUpdate)
	}{
		{"missing tenant", func(r *CredentialStatusUpdate) { r.TenantID = "" }},
		{"wrong tenant prefix", func(r *CredentialStatusUpdate) { r.TenantID = "chn_" + testProviderConfigTenantRaw }},
		{"invalid channel", func(r *CredentialStatusUpdate) { r.ChannelID = "chn_invalid" }},
		{"overflow channel", func(r *CredentialStatusUpdate) { r.ChannelID = "chn_ZZZZZZZZZZZZZZZZZZZZZZZZZZ" }},
		{"missing status", func(r *CredentialStatusUpdate) { r.Status = "" }},
		{"invalid status", func(r *CredentialStatusUpdate) { r.Status = "REVOKED" }},
		{"lowercase status", func(r *CredentialStatusUpdate) { r.Status = "disabled" }},
		{"untrimmed status", func(r *CredentialStatusUpdate) { r.Status = " ACTIVE" }},
		{"zero version", func(r *CredentialStatusUpdate) { r.ExpectedVersion = 0 }},
		{"negative version", func(r *CredentialStatusUpdate) { r.ExpectedVersion = -1 }},
		{"missing actor", func(r *CredentialStatusUpdate) { r.Actor = "" }},
		{"untrimmed actor", func(r *CredentialStatusUpdate) { r.Actor = " operator" }},
		{"actor control", func(r *CredentialStatusUpdate) { r.Actor = "operator\nadmin" }},
		{"actor byte limit", func(r *CredentialStatusUpdate) { r.Actor = strings.Repeat("中", 43) }},
		{"untrimmed reason", func(r *CredentialStatusUpdate) { r.Reason = "trailing " }},
		{"reason control", func(r *CredentialStatusUpdate) { r.Reason = "first\nsecond" }},
		{"reason byte limit", func(r *CredentialStatusUpdate) { r.Reason = strings.Repeat("中", 342) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &providerConfigStoreStub{}
			manager := &ProviderConfigManager{store: store}
			request := validProviderStatusUpdate()
			test.mutate(&request)
			if _, err := manager.UpdateChannelStatus(context.Background(), channelStatusRequest(request)); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Channel error = %v, want ErrInvalidArgument", err)
			}
			if _, err := manager.UpdateCredentialStatus(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Credential error = %v, want ErrInvalidArgument", err)
			}
			if store.channelStatusCalls != 0 || store.credentialStatusCalls != 0 {
				t.Fatal("invalid status request reached persistence")
			}
		})
	}
	for _, id := range []string{"", "chn_" + testProviderConfigCredentialRaw, "cred_invalid", "cred_ZZZZZZZZZZZZZZZZZZZZZZZZZZ"} {
		store := &providerConfigStoreStub{}
		manager := &ProviderConfigManager{store: store}
		request := validProviderStatusUpdate()
		request.CredentialID = id
		if _, err := manager.UpdateCredentialStatus(context.Background(), request); !errors.Is(err, ErrInvalidArgument) || store.credentialStatusCalls != 0 {
			t.Fatalf("invalid Credential %q: err=%v calls=%d", id, err, store.credentialStatusCalls)
		}
	}
}

func TestProviderStatusManagerPreservesMetadataWithoutCreationDependencies(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"ACTIVE", "DISABLED"} {
		t.Run(status, func(t *testing.T) {
			keyVersion := "encryption-v31"
			store := &providerConfigStoreStub{
				channelResult:    ChannelRecord{ID: testProviderConfigChannelRaw, Status: status, ConfigVersion: 8},
				credentialResult: CredentialRecord{ID: testProviderConfigCredentialRaw, Status: status, ConfigVersion: 8, KeyVersion: &keyVersion},
			}
			// Neither ID allocation nor encryption is required for status management.
			manager := &ProviderConfigManager{store: store}
			request := validProviderStatusUpdate()
			request.Status, request.Reason = status, ""
			channel, err := manager.UpdateChannelStatus(context.Background(), channelStatusRequest(request))
			if err != nil || channel.ConfigVersion != 8 || channel.Status != status || store.channelStatusRequest.TenantID != testProviderConfigTenantRaw || store.channelStatusRequest.ChannelID != testProviderConfigChannelRaw {
				t.Fatalf("Channel boundary: request=%+v result=%+v err=%v", store.channelStatusRequest, channel, err)
			}
			credential, err := manager.UpdateCredentialStatus(context.Background(), request)
			if err != nil || credential.ConfigVersion != 8 || credential.Status != status || credential.KeyVersion == nil || *credential.KeyVersion != keyVersion {
				t.Fatalf("Credential boundary: result=%+v err=%v", credential, err)
			}
			if store.credentialStatusRequest.TenantID != testProviderConfigTenantRaw || store.credentialStatusRequest.ChannelID != testProviderConfigChannelRaw || store.credentialStatusRequest.CredentialID != testProviderConfigCredentialRaw || store.credentialStatusRequest.ExpectedVersion != 7 || store.credentialStatusRequest.Actor != "operator" || store.credentialStatusRequest.Reason != "" {
				t.Fatalf("Credential request = %+v", store.credentialStatusRequest)
			}
			if store.channelCalls != 0 || store.credentialCalls != 0 || len(store.envelope) != 0 {
				t.Fatal("status update must not create configuration or secret material")
			}
			// Raw IDs accepted internally are preserved too, including a no-op version.
			request.TenantID, request.ChannelID, request.CredentialID = testProviderConfigTenantRaw, testProviderConfigChannelRaw, testProviderConfigCredentialRaw
			store.channelResult.ConfigVersion, store.credentialResult.ConfigVersion = 7, 7
			channel, err = manager.UpdateChannelStatus(context.Background(), channelStatusRequest(request))
			if err != nil || channel.ConfigVersion != 7 {
				t.Fatalf("Channel no-op version = %d, err=%v", channel.ConfigVersion, err)
			}
			credential, err = manager.UpdateCredentialStatus(context.Background(), request)
			if err != nil || credential.ConfigVersion != 7 {
				t.Fatalf("Credential no-op version = %d, err=%v", credential.ConfigVersion, err)
			}
		})
	}
}

func TestProviderStatusManagerPreservesErrors(t *testing.T) {
	t.Parallel()
	store := &providerConfigStoreStub{}
	manager := &ProviderConfigManager{store: store}
	request := validProviderStatusUpdate()
	for _, want := range []error{ErrChannelNotFound, ErrChannelVersionConflict, ErrProviderConfigUnavailable} {
		store.channelErr = want
		if _, err := manager.UpdateChannelStatus(context.Background(), channelStatusRequest(request)); !errors.Is(err, want) {
			t.Fatalf("Channel error = %v, want %v", err, want)
		}
	}
	for _, want := range []error{ErrCredentialNotFound, ErrCredentialVersionConflict, ErrProviderConfigUnavailable} {
		store.credentialErr = want
		if _, err := manager.UpdateCredentialStatus(context.Background(), request); !errors.Is(err, want) {
			t.Fatalf("Credential error = %v, want %v", err, want)
		}
	}
}

func TestProviderStatusManagerCancellationAndUnavailable(t *testing.T) {
	t.Parallel()
	store := &providerConfigStoreStub{}
	manager := &ProviderConfigManager{store: store}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := validProviderStatusUpdate()
	if _, err := manager.UpdateChannelStatus(ctx, channelStatusRequest(request)); !errors.Is(err, context.Canceled) || store.channelStatusCalls != 0 {
		t.Fatalf("canceled Channel update reached store: err=%v calls=%d", err, store.channelStatusCalls)
	}
	if _, err := manager.UpdateCredentialStatus(ctx, request); !errors.Is(err, context.Canceled) || store.credentialStatusCalls != 0 {
		t.Fatalf("canceled Credential update reached store: err=%v calls=%d", err, store.credentialStatusCalls)
	}
	for _, missing := range []*ProviderConfigManager{nil, {}} {
		if _, err := missing.UpdateChannelStatus(context.Background(), channelStatusRequest(request)); !errors.Is(err, ErrProviderConfigUnavailable) {
			t.Fatalf("Channel error = %v, want unavailable", err)
		}
		if _, err := missing.UpdateCredentialStatus(context.Background(), request); !errors.Is(err, ErrProviderConfigUnavailable) {
			t.Fatalf("Credential error = %v, want unavailable", err)
		}
	}
}

func TestProviderCatalogPreservesConfigurationVersion(t *testing.T) {
	t.Parallel()
	keyVersion := "encryption-v31"
	catalog, err := NewCatalog(catalogRepositoryStub{
		listChannels: func(context.Context, ListQuery) ([]ChannelRecord, error) {
			return []ChannelRecord{{ID: testProviderConfigChannelRaw, TenantID: testProviderConfigTenantRaw, ConfigVersion: 7}}, nil
		},
		listCredentials: func(context.Context, ListQuery) ([]CredentialRecord, error) {
			return []CredentialRecord{{ID: testProviderConfigCredentialRaw, TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, ConfigVersion: 8, KeyVersion: &keyVersion}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	channels, err := catalog.ListChannels(context.Background(), ScopedPageRequest{TenantID: "ten_" + testProviderConfigTenantRaw})
	if err != nil || len(channels.Data) != 1 || channels.Data[0].ConfigVersion != 7 {
		t.Fatalf("channels = %+v, err=%v", channels, err)
	}
	credentials, err := catalog.ListCredentials(context.Background(), ChildPageRequest{TenantID: "ten_" + testProviderConfigTenantRaw, ParentID: "chn_" + testProviderConfigChannelRaw})
	if err != nil || len(credentials.Data) != 1 || credentials.Data[0].ConfigVersion != 8 || credentials.Data[0].KeyVersion == nil || *credentials.Data[0].KeyVersion != keyVersion {
		t.Fatalf("credentials = %+v, err=%v", credentials, err)
	}
}
