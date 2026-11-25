package postgres

import (
	"bytes"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

func TestPostgresStorageProfileCredentialUpsert(t *testing.T) {
	f := newIntegrationFixture(t)
	keys, err := secrets.NewSingleKeyring("test-v1", bytes.Repeat([]byte{0x42}, secrets.AES256KeySize))
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSystemSettingsRepository(f.pool, keys, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	access, secret := "test-access", "test-secret"
	profile := controlplane.StorageProfileUpdate{ID: "test-r2", Name: "R2", Provider: "S3", Bucket: "image", Endpoint: "https://storage.example", Region: "auto", Secure: true, AccessKey: &access, SecretKey: &secret}
	save := func() {
		t.Helper()
		if _, err := store.saveStorageProfiles(t.Context(), tx, []controlplane.StorageProfileUpdate{profile}); err != nil {
			t.Fatal(err)
		}
		var saved controlplane.SystemSettingsRuntime
		if err := store.loadStorageProfiles(t.Context(), tx, &saved); err != nil {
			t.Fatal(err)
		}
		if len(saved.StorageProfilesRuntime) != 1 {
			t.Fatal("profile not saved")
		}
		got := saved.StorageProfilesRuntime[0]
		if got.Name != profile.Name || got.AccessKey != access || got.SecretKey != secret {
			t.Fatal("profile metadata or decrypted credentials differ")
		}
	}
	save()
	profile.Name, profile.AccessKey, profile.SecretKey = "renamed", nil, nil
	save()
	empty, spaces := "", "  \t "
	profile.AccessKey, profile.SecretKey = &empty, &spaces
	save()
	secret = "rotated-test-secret"
	profile.SecretKey = &secret
	save()
}

func TestStorageProfileCredentialsAreBoundToProfileIdentity(t *testing.T) {
	t.Parallel()
	keyring, err := secrets.NewSingleKeyring("test-v1", bytes.Repeat([]byte{0x42}, secrets.AES256KeySize))
	if err != nil {
		t.Fatal(err)
	}
	repository := &SystemSettingsRepository{keyring: keyring, keyVersion: "test-v1"}
	credential := " storage-secret "
	envelope, version, err := repository.sealStorageProfileCredential("media", &credential)
	if err != nil || version == nil {
		t.Fatalf("seal storage credential: version=%v, error=%v", version, err)
	}
	keyVersion := pgtype.Text{String: *version, Valid: true}
	plain, err := repository.openStorageProfileCredential("media", keyVersion, envelope)
	if err != nil || string(plain) != "storage-secret" {
		t.Fatalf("open storage credential: plain=%q, error=%v", plain, err)
	}
	if _, err := repository.openStorageProfileCredential("other-media", keyVersion, envelope); err == nil {
		t.Fatal("storage credential could be opened for a different profile")
	}
}
