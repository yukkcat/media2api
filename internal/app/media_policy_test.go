package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestMediaDefaultsFreezeRetentionBeforeSettingsChange(t *testing.T) {
	settings := &proxySettingsStore{value: controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{
		StorageMode: controlplane.StorageModeProfile, DefaultStorageProfileID: "archive",
		UploadTimeoutSeconds: 30,
		OutputSaveMode:       channelpolicy.SaveOnDemand, ArtifactURLTTLSeconds: 600,
	}}}
	app := &Application{config: Config{ArtifactURLTTL: 15 * time.Minute}, systemSettingsStore: settings}
	defaults, err := app.mediaDefaultsResolver()(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	frozen := channelpolicy.ResolveMedia(defaults, channelpolicy.Media{}, "BASE64", "URL", "")
	settings.value.OutputSaveMode = channelpolicy.SaveManaged
	settings.value.OutputRetentionHours = 12
	settings.value.ArtifactURLTTLSeconds = 1200
	updated, err := app.mediaDefaultsResolver()(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if frozen.OutputSaveMode != channelpolicy.SaveOnDemand || frozen.ArtifactURLTTLSeconds != 600 ||
		frozen.OutputStorage() != "S3" || frozen.StorageProfileID != "archive" || frozen.Delivery != "FORCE_BASE64" {
		t.Fatalf("old task policy changed: %+v", frozen)
	}
	if updated.OutputSaveMode != channelpolicy.SaveManaged || updated.OutputRetentionHours == nil || *updated.OutputRetentionHours != 12 || updated.ArtifactURLTTLSeconds != 1200 || updated.Storage != "S3" {
		t.Fatalf("new task did not observe settings: %+v", updated)
	}
	settings.err = errors.New("settings unavailable")
	if _, err := app.mediaDefaultsResolver()(context.Background()); err == nil {
		t.Fatal("accepted unavailable settings when freezing a new task")
	}
}

func TestMediaDefaultsWithoutSettingsUseOnDemandAndEnvironmentStore(t *testing.T) {
	app := &Application{config: Config{
		ObjectStoreDriver: "s3", ArtifactURLTTL: 25 * time.Minute,
		ObjectStorePublicEndpoint: "https://cdn.example", ClientKeyPepper: []byte("test-signing-key"),
	}}
	defaults, err := app.mediaDefaultsResolver()(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if defaults.OutputSaveMode != channelpolicy.SaveOnDemand || defaults.ArtifactURLTTLSeconds != 1500 ||
		defaults.Storage != "S3" || defaults.StorageProfileID != "environment" {
		t.Fatalf("environment defaults changed: %+v", defaults)
	}
	urlPolicy := channelpolicy.ResolveMedia(defaults, channelpolicy.Media{}, "URL", "URL", "")
	base64Policy := channelpolicy.ResolveMedia(defaults, channelpolicy.Media{}, "BASE64", "URL", "")
	if urlPolicy.OutputStorage() != "S3" || base64Policy.OutputStorage() != "S3" {
		t.Fatalf("unexpected output store: URL = %+v, Base64 = %+v", urlPolicy, base64Policy)
	}
}

func TestMediaDefaultsRejectInvalidPersistedSaveMode(t *testing.T) {
	for _, mode := range []string{"", "INHERIT", "LEGACY"} {
		settings := &proxySettingsStore{value: controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{
			StorageMode: controlplane.StorageModeLocal, OutputSaveMode: mode,
			UploadTimeoutSeconds: 30, ArtifactURLTTLSeconds: 900,
		}}}
		app := &Application{systemSettingsStore: settings}
		if _, err := app.mediaDefaultsResolver()(t.Context()); err == nil {
			t.Fatalf("accepted invalid persisted output_save_mode %q", mode)
		}
	}
}

func TestMediaDefaultsLocalEndpointDoesNotOverrideCloudStore(t *testing.T) {
	settings := &proxySettingsStore{value: controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{
		StorageMode: controlplane.StorageModeProfile, DefaultStorageProfileID: "archive",
		UploadTimeoutSeconds: 30,
		OutputSaveMode:       channelpolicy.SaveManaged, ArtifactURLTTLSeconds: 600,
	}}}
	app := &Application{
		config:              Config{ObjectStoreDriver: "s3", ObjectStorePublicEndpoint: "https://cdn.example", ClientKeyPepper: []byte("test-signing-key")},
		systemSettingsStore: settings,
	}
	resolve := func() channelpolicy.Media {
		t.Helper()
		defaults, err := app.mediaDefaultsResolver()(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return channelpolicy.ResolveMedia(defaults, channelpolicy.Media{}, "URL", "URL", "")
	}
	settings.value.LocalPublicEndpoint = "http://localhost:8080"
	if got := resolve(); got.OutputStorage() != "S3" || got.StorageProfileID != "archive" {
		t.Fatalf("local endpoint changed selected cloud storage: %+v", got)
	}
}
