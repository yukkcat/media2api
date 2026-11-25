package postgres

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

func proxySettingsTestRepository(t *testing.T) *SystemSettingsRepository {
	t.Helper()
	keyring, err := secrets.NewSingleKeyring("test-v1", bytes.Repeat([]byte{0x42}, secrets.AES256KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return &SystemSettingsRepository{keyring: keyring, keyVersion: "test-v1"}
}

func TestSealOutboundProxyPreservesClearsAndEncrypts(t *testing.T) {
	t.Parallel()
	repository := proxySettingsTestRepository(t)
	empty := "  "
	for _, test := range []struct {
		name    string
		input   *string
		wantSet bool
	}{
		{name: "omitted"}, {name: "clear", input: &empty, wantSet: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			envelope, version, set, err := repository.sealOutboundProxy(test.input)
			if err != nil || envelope != nil || version != nil || set != test.wantSet {
				t.Fatalf("incorrect %s proxy update: set=%t err=%v", test.name, set, err)
			}
		})
	}
	raw := "  socks5h://test-user:test-password@proxy.example:1080  "
	envelope, version, set, err := repository.sealOutboundProxy(&raw)
	if err != nil || !set || version == nil || *version != repository.keyVersion || len(envelope) == 0 {
		t.Fatalf("could not seal proxy: set=%t err=%v", set, err)
	}
	if bytes.Contains(envelope, []byte("test-password")) || bytes.Contains(envelope, []byte("proxy.example")) {
		t.Fatal("proxy stored as plaintext")
	}
	plain, err := repository.keyring.Open(*version, envelope, []byte(systemOutboundProxyAssociatedData))
	if err != nil || string(plain) != "socks5h://test-user:test-password@proxy.example:1080" {
		t.Fatal("proxy envelope did not recover trimmed configuration")
	}
	if _, err := repository.keyring.Open(*version, envelope, []byte(storageProfileAssociatedData+"media")); err == nil {
		t.Fatal("proxy envelope accepted storage profile associated data")
	}
	if _, _, _, err := (&SystemSettingsRepository{keyVersion: "test-v1"}).sealOutboundProxy(&raw); !errors.Is(err, controlplane.ErrSystemSettingsUnavailable) {
		t.Fatal("saving a proxy without a keyring must fail")
	}
}

func TestDecodeOutboundProxyKeepsSecretOutOfPublicProjection(t *testing.T) {
	t.Parallel()
	repository := proxySettingsTestRepository(t)
	raw := "http://test-user:test-password@proxy.example:8080"
	envelope, version, _, err := repository.sealOutboundProxy(&raw)
	if err != nil {
		t.Fatal(err)
	}
	now := pgtype.Timestamptz{Time: time.Date(2026, time.November, 11, 0, 0, 0, 0, time.UTC), Valid: true}
	row := systemSettingsRecord{ConfigVersion: 7, CreatedAt: now, UpdatedAt: now, OutboundProxyUrlEnvelope: envelope, OutboundProxyUrlVersion: version}
	for _, test := range []struct {
		name    string
		repo    *SystemSettingsRepository
		wantURL string
	}{
		{name: "runtime with key", repo: repository, wantURL: raw},
		{name: "redacted without key", repo: &SystemSettingsRepository{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, err := test.repo.decode(row)
			if err != nil {
				t.Fatal(err)
			}
			if !value.OutboundProxyConfigured || value.OutboundProxyURL != test.wantURL {
				t.Fatal("decoded configured flag or runtime URL is incorrect")
			}
			public, err := json.Marshal(value.SystemSettings)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(public, []byte("test-password")) || bytes.Contains(public, []byte("proxy.example")) || bytes.Contains(public, []byte("OutboundProxyURL")) {
				t.Fatal("proxy secret leaked into public settings projection")
			}
		})
	}
	row.OutboundProxyUrlEnvelope = nil
	row.OutboundProxyUrlVersion = nil
	value, err := repository.decode(row)
	if err != nil || value.OutboundProxyConfigured || value.OutboundProxyURL != "" {
		t.Fatal("cleared proxy remained configured")
	}
	row.OutboundProxyUrlEnvelope = envelope
	if _, err := repository.decode(row); err == nil {
		t.Fatal("envelope missing key version was accepted")
	}
	row.OutboundProxyUrlVersion = version
	damaged := append([]byte(nil), envelope...)
	damaged[len(damaged)-1] ^= 1
	row.OutboundProxyUrlEnvelope = damaged
	if _, err := repository.decode(row); err == nil {
		t.Fatal("damaged proxy envelope was accepted")
	}
}
