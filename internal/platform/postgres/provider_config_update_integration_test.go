package postgres

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresProviderConfigEditsShareStatusVersion(t *testing.T) {
	for _, kind := range []string{"Channel"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			before := target.read(t)
			updated, err := updateProviderConfigForTest(target, 1)
			if err != nil || updated.Version != 2 || updated.Status != before.Status {
				t.Fatalf("configuration update = %+v, %v", updated, err)
			}
			switch record := updated.Metadata.(type) {
			case controlplane.ChannelRecord:
				if record.Name != "edited" || record.MaxRemoteOperations != 13 || record.BaseURL == nil || *record.BaseURL != "https://edited.example.invalid/v1" {
					t.Fatalf("Channel configuration = %+v", record)
				}
			case controlplane.CredentialRecord:
				if record.Name != "edited" || record.Priority != 2 || record.Weight != 5 || !record.SecretConfigured {
					t.Fatalf("Credential configuration = %+v", record)
				}
			}
			if listed := target.read(t); !reflect.DeepEqual(listed, updated) {
				t.Fatalf("saved and listed configurations differ: %+v, %+v", updated, listed)
			}
			if _, err := updateProviderConfigForTest(target, 1); !errors.Is(err, target.conflict()) {
				t.Fatalf("stale configuration update = %v", err)
			}
			noop, err := updateProviderConfigForTest(target, 2)
			if err != nil || !reflect.DeepEqual(noop, updated) {
				t.Fatalf("unchanged configuration = %+v, %v", noop, err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, updated) {
				t.Fatalf("stale or no-op edit changed persisted configuration: %+v", after)
			}
			if _, err := target.update(context.Background(), "DISABLED", 1); !errors.Is(err, target.conflict()) {
				t.Fatalf("status accepted pre-edit version: %v", err)
			}
			disabled, err := target.update(context.Background(), "DISABLED", 2)
			if err != nil || disabled.Version != 3 || !reflect.DeepEqual(disabled.Metadata, updated.Metadata) {
				t.Fatalf("status after edit = %+v, %v", disabled, err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, disabled) {
				t.Fatalf("disabled configuration was not persisted: %+v", after)
			}
			var envelope []byte
			var keyVersion string
			if err := fixture.pool.QueryRow(context.Background(), `SELECT secret_envelope, key_version FROM provider_credentials WHERE id = $1`, target.credentialID).Scan(&envelope, &keyVersion); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(envelope, []byte("opaque-test-envelope")) || keyVersion != "encryption-v7" {
				t.Fatal("configuration edit changed the encrypted secret or key version")
			}
		})
	}
}

func TestPostgresProviderConfigEditCommitFailureRollsBack(t *testing.T) {
	for _, kind := range []string{"Channel"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			before := target.read(t)
			recoverCommit := rejectUpdateCommit(t, fixture, target.resourceTable())
			if _, err := updateProviderConfigForTest(target, 1); !errors.Is(err, controlplane.ErrProviderConfigUnavailable) {
				t.Fatalf("commit failure = %v", err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, before) {
				t.Fatal("failed commit persisted a configuration change")
			}
			recoverCommit()
			updated, err := updateProviderConfigForTest(target, 1)
			if err != nil || updated.Version != 2 || updated.Status != before.Status {
				t.Fatalf("retry after commit recovery: %+v, %v", updated, err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, updated) {
				t.Fatalf("retry was not persisted: %+v", after)
			}
		})
	}
}

func TestPostgresProviderConfigEditOwnershipIsScoped(t *testing.T) {
	for _, kind := range []string{"Channel"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			before := target.read(t)
			wrongTenant, wrongChannel := target, target
			wrongTenant.tenantID = ulid.Make().String()
			wrongChannel.channelID = ulid.Make().String()
			for _, invalid := range []providerStatusTarget{wrongTenant, wrongChannel} {
				if _, err := updateProviderConfigForTest(invalid, 1); !errors.Is(err, target.notFound()) {
					t.Fatalf("out-of-scope edit = %v", err)
				}
			}
			if after := target.read(t); !reflect.DeepEqual(after, before) {
				t.Fatal("out-of-scope edit changed configuration")
			}
		})
	}
}

func updateProviderConfigForTest(target providerStatusTarget, version int64) (providerStatusTestRecord, error) {
	name, limit := "edited", 13
	if target.kind == "Channel" {
		url := "https://edited.example.invalid/v1"
		record, err := target.repository.UpdateChannel(context.Background(), controlplane.ChannelConfigUpdate{
			TenantID: target.tenantID, ChannelID: target.channelID, Name: &name, BaseURL: &url,
			MaxRemoteOperations: &limit, ExpectedVersion: version, Actor: "integration-operator", Reason: "rebalance",
		})
		return channelStatusTestRecord(record), err
	}
	return providerStatusTestRecord{}, errors.New("credential configuration editing is not supported")
}

func TestPostgresOperatorWorksWithoutAdministrativeAuditTables(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	for _, table := range []string{
		"channel_model_selection_events", "channel_model_mapping_audit_events",
		"client_key_protocol_audit_events", "credential_config_audit_events", "channel_config_audit_events",
		"model_revision_activation_audit_events", "credential_status_audit_events", "channel_status_audit_events",
		"client_key_status_audit_events", "client_protocol_template_audit_events", "protocol_template_audit_events",
	} {
		var exists bool
		if err := fixture.pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Fatalf("removed administrative audit table still exists: %s", table)
		}
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatalf("current schema without administrative audit tables rejected: %v", err)
	}
}
