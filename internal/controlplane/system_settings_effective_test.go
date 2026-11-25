package controlplane

import (
	"context"
	"testing"
)

func TestResolveStorageModeUsesEnvironmentOnlyForApplicationDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, driver, mode, want string
	}{
		{"environment local", "local", StorageModeEnvironment, StorageModeLocal},
		{"environment default", "", StorageModeEnvironment, StorageModeLocal},
		{"environment s3", "s3", StorageModeEnvironment, StorageModeProfile},
		{"explicit local", "s3", StorageModeLocal, StorageModeLocal},
		{"explicit profile", "local", StorageModeProfile, StorageModeProfile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveStorageMode(tc.mode, tc.driver); got != tc.want {
				t.Fatalf("resolved mode = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestEnvironmentStorageModeIsNotAcceptedBySettingsAPI(t *testing.T) {
	manager, err := NewSystemSettingsManager(&systemSettingsStoreStub{})
	if err != nil {
		t.Fatal(err)
	}
	request := validSystemSettingsUpdate()
	request.StorageMode = StorageModeEnvironment
	if _, err := manager.SaveSystemSettings(context.Background(), request); err == nil {
		t.Fatal("Operator API accepted the internal environment-mode sentinel")
	}
}
