package postgres

import (
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresStorageProfileRejectsReservedEnvironment(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewSystemSettingsRepository(fixture.pool, nil, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := fixture.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := repository.saveStorageProfiles(t.Context(), tx, []controlplane.StorageProfileUpdate{{
		ID: controlplane.EnvironmentStorageProfileID, Name: "Override", Provider: controlplane.StorageProviderS3,
		Endpoint: "https://override.example", Bucket: "other",
	}}); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("creating a reserved profile error = %v, want ErrInvalidArgument", err)
	}
	if _, err := repository.SaveSystemSettings(t.Context(), controlplane.SystemSettingsUpdate{
		StorageMode: controlplane.StorageModeProfile, DefaultStorageProfileID: controlplane.EnvironmentStorageProfileID,
	}); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("selecting a reserved profile error = %v, want ErrInvalidArgument", err)
	}
}
