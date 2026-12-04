package controlplane

import (
	"context"
	"errors"
	"testing"
)

type systemSettingsStoreStub struct {
	request  SystemSettingsUpdate
	settings SystemSettingsRuntime
}

func (stub *systemSettingsStoreStub) GetSystemSettings(context.Context) (SystemSettingsRuntime, error) {
	return stub.settings, nil
}

func (stub *systemSettingsStoreStub) SaveSystemSettings(_ context.Context, request SystemSettingsUpdate) (SystemSettingsRuntime, error) {
	stub.request = request
	return SystemSettingsRuntime{SystemSettings: SystemSettings{ConfigVersion: request.ExpectedVersion + 1, StorageMode: request.StorageMode}}, nil
}

func validSystemSettingsUpdate() SystemSettingsUpdate {
	return SystemSettingsUpdate{
		ExpectedVersion:        3,
		OutputSaveMode:         "ON_DEMAND",
		StorageMode:            StorageModeLocal,
		ResponseDeliveryPolicy: DeliveryPolicyRequest,
		DefaultOutputFormat:    OutputFormatNone,
		UploadTimeoutSeconds:   60,
		ArtifactURLTTLSeconds:  900,
	}
}

func TestSaveSystemSettingsNormalizesEnumAndEndpointValues(t *testing.T) {
	store := &systemSettingsStoreStub{}
	manager, err := NewSystemSettingsManager(store)
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	request := validSystemSettingsUpdate()
	request.StorageMode = " local "
	request.ResponseDeliveryPolicy = " default_url "
	profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: " s3 ", Endpoint: "https://objects.example", Bucket: "media2api"}}
	request.StorageProfiles = &profiles
	proxy := " socks5h://proxy.example:1080 "
	request.OutboundProxyURL = &proxy
	if _, err := manager.SaveSystemSettings(context.Background(), request); err != nil {
		t.Fatalf("SaveSystemSettings() error = %v", err)
	}
	if store.request.OutputSaveMode != "ON_DEMAND" || store.request.StorageMode != StorageModeLocal ||
		store.request.ResponseDeliveryPolicy != DeliveryPolicyDefaultURL ||
		store.request.StorageProfiles == nil || (*store.request.StorageProfiles)[0].Provider != StorageProviderS3 {
		t.Fatalf("enum values were not normalized: %+v", store.request)
	}
	if store.request.OutboundProxyURL == nil || *store.request.OutboundProxyURL != "socks5h://proxy.example:1080" {
		t.Fatalf("proxy URL was not trimmed: %+v", store.request)
	}
}

func TestSaveSystemSettingsRejectsInvalidValuesBeforeStore(t *testing.T) {
	store := &systemSettingsStoreStub{}
	manager, err := NewSystemSettingsManager(store)
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*SystemSettingsUpdate)
	}{
		{name: "version", mutate: func(request *SystemSettingsUpdate) { request.ExpectedVersion = 0 }},
		{name: "delivery", mutate: func(request *SystemSettingsUpdate) { request.ResponseDeliveryPolicy = "unknown" }},
		{name: "output format", mutate: func(request *SystemSettingsUpdate) { request.DefaultOutputFormat = "gif" }},
		{name: "profile without id", mutate: func(request *SystemSettingsUpdate) { request.StorageMode = StorageModeProfile }},
		{name: "unsupported storage provider", mutate: func(request *SystemSettingsUpdate) {
			profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: "R2", Endpoint: "https://objects.example", Bucket: "media2api"}}
			request.StorageProfiles = &profiles
		}},
		{name: "environment mode", mutate: func(request *SystemSettingsUpdate) { request.StorageMode = StorageModeEnvironment }},
		{name: "missing save mode", mutate: func(request *SystemSettingsUpdate) { request.OutputSaveMode = "" }},
		{name: "legacy mode", mutate: func(request *SystemSettingsUpdate) { request.OutputSaveMode = "LEGACY" }},
		{name: "timeout", mutate: func(request *SystemSettingsUpdate) { request.UploadTimeoutSeconds = 0 }},
		{name: "upstream timeout low", mutate: func(request *SystemSettingsUpdate) { request.UpstreamTimeoutSeconds = 4 }},
		{name: "upstream timeout high", mutate: func(request *SystemSettingsUpdate) { request.UpstreamTimeoutSeconds = 1801 }},
		{name: "input download timeout low", mutate: func(request *SystemSettingsUpdate) { request.InputDownloadTimeoutSeconds = 4 }},
		{name: "input download timeout high", mutate: func(request *SystemSettingsUpdate) { request.InputDownloadTimeoutSeconds = 601 }},
		{name: "sync wait timeout low", mutate: func(request *SystemSettingsUpdate) { request.SyncWaitTimeoutSeconds = 4 }},
		{name: "sync wait timeout high", mutate: func(request *SystemSettingsUpdate) { request.SyncWaitTimeoutSeconds = 1801 }},
		{name: "ttl", mutate: func(request *SystemSettingsUpdate) { request.ArtifactURLTTLSeconds = 604801 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := validSystemSettingsUpdate()
			test.mutate(&request)
			if _, err := manager.SaveSystemSettings(context.Background(), request); err == nil {
				t.Fatal("SaveSystemSettings() accepted invalid request")
			}
			if store.request != (SystemSettingsUpdate{}) {
				t.Fatalf("store was called for invalid request: %+v", store.request)
			}
		})
	}
}

func TestSaveSystemSettingsRequiresSelectedProfileCredentials(t *testing.T) {
	manager, err := NewSystemSettingsManager(&systemSettingsStoreStub{})
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	request := validSystemSettingsUpdate()
	request.StorageMode = StorageModeProfile
	request.DefaultStorageProfileID = "media"
	profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: StorageProviderS3, Endpoint: "https://objects.example", Bucket: "media2api"}}
	request.StorageProfiles = &profiles
	if _, err := manager.SaveSystemSettings(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("SaveSystemSettings() without credentials error = %v, want ErrInvalidArgument", err)
	}

	access, secret := "access", "secret"
	profiles[0].AccessKey, profiles[0].SecretKey = &access, &secret
	store := &systemSettingsStoreStub{}
	manager, err = NewSystemSettingsManager(store)
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	if _, err := manager.SaveSystemSettings(context.Background(), request); err != nil {
		t.Fatalf("SaveSystemSettings() with new credentials error = %v", err)
	}

	store = &systemSettingsStoreStub{settings: SystemSettingsRuntime{SystemSettings: SystemSettings{
		StorageProfiles: []StorageProfile{{ID: "media", AccessKeyConfigured: true, SecretKeyConfigured: true}},
	}}}
	manager, _ = NewSystemSettingsManager(store)
	request.StorageProfiles = nil
	if _, err := manager.SaveSystemSettings(context.Background(), request); err != nil {
		t.Fatalf("SaveSystemSettings() preserving an existing profile and credentials error = %v", err)
	}
	empty, spaces := "", "  \t "
	profiles[0].AccessKey, profiles[0].SecretKey = &empty, &spaces
	request.StorageProfiles = &profiles
	if _, err := manager.SaveSystemSettings(context.Background(), request); err != nil {
		t.Fatalf("SaveSystemSettings() with blank credentials on the selected profile: %v", err)
	}
}

func TestSaveSystemSettingsRejectsReservedEnvironmentProfile(t *testing.T) {
	for _, selectionOnly := range []bool{false, true} {
		store := &systemSettingsStoreStub{}
		manager, err := NewSystemSettingsManager(store)
		if err != nil {
			t.Fatal(err)
		}
		request := validSystemSettingsUpdate()
		if selectionOnly {
			request.StorageMode = StorageModeProfile
			request.DefaultStorageProfileID = EnvironmentStorageProfileID
		} else {
			profiles := []StorageProfileUpdate{{
				ID: " environment ", Name: "Override", Provider: StorageProviderS3,
				Endpoint: "https://override.example", Bucket: "other-bucket",
			}}
			request.StorageProfiles = &profiles
		}
		if _, err := manager.SaveSystemSettings(t.Context(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("SaveSystemSettings(selectionOnly=%v) error = %v, want ErrInvalidArgument", selectionOnly, err)
		}
		if store.request != (SystemSettingsUpdate{}) {
			t.Fatalf("reserved profile reached persistence: %+v", store.request)
		}
	}
}

func TestSaveSystemSettingsSelectsSavedProfileThroughCredentialPath(t *testing.T) {
	store := &systemSettingsStoreStub{settings: SystemSettingsRuntime{SystemSettings: SystemSettings{
		StorageProfiles: []StorageProfile{{
			ID: "media", AccessKeyConfigured: true, SecretKeyConfigured: true,
		}},
	}}}
	manager, err := NewSystemSettingsManager(store)
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	request := validSystemSettingsUpdate()
	request.StorageMode = StorageModeProfile
	request.DefaultStorageProfileID = "media"

	if _, err := manager.SaveSystemSettings(context.Background(), request); err != nil {
		t.Fatalf("SaveSystemSettings() selecting a persisted profile through normal credential lookup error = %v", err)
	}
	if store.request.DefaultStorageProfileID != "media" {
		t.Fatalf("saved profile = %q, want media", store.request.DefaultStorageProfileID)
	}
}

func TestSaveSystemSettingsRejectsMalformedEndpoints(t *testing.T) {
	manager, err := NewSystemSettingsManager(&systemSettingsStoreStub{})
	if err != nil {
		t.Fatalf("NewSystemSettingsManager() error = %v", err)
	}
	for _, test := range []struct {
		name  string
		field func(*SystemSettingsUpdate)
	}{
		{name: "local host missing", field: func(request *SystemSettingsUpdate) { request.LocalPublicEndpoint = "https://" }},
		{name: "profile endpoint query", field: func(request *SystemSettingsUpdate) {
			profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: StorageProviderS3, Endpoint: "https://objects.example?token=secret", Bucket: "media2api"}}
			request.StorageProfiles = &profiles
		}},
		{name: "profile endpoint path", field: func(request *SystemSettingsUpdate) {
			profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: StorageProviderS3, Endpoint: "https://objects.example/media", Bucket: "media2api"}}
			request.StorageProfiles = &profiles
		}},
		{name: "public credentials", field: func(request *SystemSettingsUpdate) {
			profiles := []StorageProfileUpdate{{ID: "media", Name: "Media", Provider: StorageProviderS3, Endpoint: "https://objects.example", PublicEndpoint: "https://user:pass@cdn.example", Bucket: "media2api"}}
			request.StorageProfiles = &profiles
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := validSystemSettingsUpdate()
			test.field(&request)
			if _, err := manager.SaveSystemSettings(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("SaveSystemSettings() error = %v, want ErrInvalidArgument", err)
			}
		})
	}
}
