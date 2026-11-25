package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	objectstoreplatform "github.com/yukkcat/media2api/internal/platform/objectstore"
)

func TestObjectStoreConfigDiscoversOnlyConfiguredStorage(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		driver   string
		profiles []controlplane.StorageProfileRuntime
		want     []string
	}{
		{name: "local", driver: "local", want: []string{"local"}},
		{name: "default local", want: []string{"local"}},
		{name: "remote environment", driver: "s3", want: []string{"local", "profile:environment"}},
		{
			name: "named remote profile", driver: "local",
			profiles: []controlplane.StorageProfileRuntime{{
				StorageProfile: controlplane.StorageProfile{ID: "images", Endpoint: "https://storage.example.test", Bucket: "media2api"},
				AccessKey:      "test-access", SecretKey: "test-secret",
			}},
			want: []string{"local", "profile:images"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			app := &Application{
				config: Config{
					ObjectStoreDriver: test.driver, ObjectStoreRoot: t.TempDir(),
					ObjectStoreEndpoint: "http://minio:9000", ObjectStoreBucket: "media2api",
					ObjectStoreAccessKey: "test-access", ObjectStoreSecretKey: "test-secret",
				},
				runtimeSettings: &controlplane.SystemSettingsRuntime{StorageProfilesRuntime: test.profiles},
			}
			router, err := objectstoreplatform.NewRouter(context.Background(), app.objectStoreConfig)
			if err != nil {
				t.Fatal(err)
			}
			if got := router.StoreNames(); !slices.Equal(got, test.want) {
				t.Fatalf("cleanup stores = %v, want %v", got, test.want)
			}
		})
	}
}

func TestObjectStoreConfigRejectsPersistedEnvironmentOverride(t *testing.T) {
	t.Parallel()
	for _, driver := range []string{"local", "s3"} {
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			app := &Application{
				config: Config{ObjectStoreDriver: driver, ObjectStoreEndpoint: "https://environment.example", ObjectStoreBucket: "original"},
				runtimeSettings: &controlplane.SystemSettingsRuntime{StorageProfilesRuntime: []controlplane.StorageProfileRuntime{{
					StorageProfile: controlplane.StorageProfile{ID: controlplane.EnvironmentStorageProfileID, Endpoint: "https://override.example", Bucket: "other"},
				}}},
			}
			config, err := app.objectStoreConfig(t.Context())
			if err == nil || !strings.Contains(err.Error(), "reserved environment") {
				t.Fatalf("environment override error = %v", err)
			}
			if profile, exists := config.Profiles[controlplane.EnvironmentStorageProfileID]; exists &&
				(profile.Endpoint != app.config.ObjectStoreEndpoint || profile.Bucket != app.config.ObjectStoreBucket) {
				t.Fatalf("environment storage was overwritten: %+v", profile)
			}
		})
	}
}

func TestObjectStoreConfigSeparatesLocalAndCloudPublicEndpoints(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, driver, configured, want string
		settings                       *controlplane.SystemSettingsRuntime
	}{
		{name: "cloud CDN is not the API endpoint", driver: "s3", configured: "https://cdn.example"},
		{name: "local environment endpoint", driver: "local", configured: "https://api.example/", want: "https://api.example"},
		{name: "default local environment endpoint", configured: "https://api.example", want: "https://api.example"},
		{name: "empty settings disable environment local endpoint", driver: "local", configured: "https://api.example", settings: &controlplane.SystemSettingsRuntime{}},
		{name: "empty settings do not use cloud CDN", driver: "r2", configured: "https://cdn.example", settings: &controlplane.SystemSettingsRuntime{}},
		{
			name: "explicit API endpoint with cloud CDN", driver: "s3", configured: "https://cdn.example", want: "https://api.example/media",
			settings: &controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{LocalPublicEndpoint: " https://api.example/media/ "}},
		},
		{
			name: "localhost remains valid for local clients", driver: "s3", configured: "https://cdn.example", want: "http://localhost:8080",
			settings: &controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{LocalPublicEndpoint: "http://localhost:8080"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			app := &Application{
				config:          Config{ObjectStoreDriver: test.driver, ObjectStorePublicEndpoint: test.configured},
				runtimeSettings: test.settings,
			}
			config, err := app.objectStoreConfig(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if config.LocalPublicEndpoint != test.want {
				t.Fatalf("local public endpoint = %q, want %q", config.LocalPublicEndpoint, test.want)
			}
			if test.driver != "" && test.driver != "local" {
				cloud := config.Profiles[controlplane.EnvironmentStorageProfileID]
				if cloud.PublicEndpoint != test.configured {
					t.Fatalf("cloud public endpoint = %q, want %q", cloud.PublicEndpoint, test.configured)
				}
			} else if len(config.Profiles) != 0 {
				t.Fatal("local deployment unexpectedly configured a cloud backend")
			}
		})
	}
}
