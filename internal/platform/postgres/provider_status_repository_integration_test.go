package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func TestPostgresProviderStatusTransitionsAreVersioned(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			before := target.read(t)
			if before.Version != 1 || before.Status != "ACTIVE" {
				t.Fatalf("initial metadata = %+v", before)
			}
			disabled, err := target.update(context.Background(), "DISABLED", 1)
			if err != nil || disabled.Version != 2 || disabled.Status != "DISABLED" || disabled.UpdatedAt.Before(before.UpdatedAt) {
				t.Fatalf("disable = %+v, %v", disabled, err)
			}
			if !reflect.DeepEqual(before.Metadata, disabled.Metadata) {
				t.Fatalf("status update changed unrelated metadata: before %+v, after %+v", before, disabled)
			}
			if listed := target.read(t); !reflect.DeepEqual(listed, disabled) {
				t.Fatalf("list/status projections differ: list %+v, status %+v", listed, disabled)
			}
			if _, err := target.update(context.Background(), "DISABLED", 1); !errors.Is(err, target.conflict()) {
				t.Fatalf("stale same-state error = %v, want conflict", err)
			}
			noop, err := target.update(context.Background(), "DISABLED", 2)
			if err != nil || !reflect.DeepEqual(noop, disabled) {
				t.Fatalf("no-op = %+v, %v", noop, err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, disabled) {
				t.Fatalf("no-op changed persisted state: %+v", after)
			}
			enabled, err := target.update(context.Background(), "ACTIVE", 2)
			if err != nil || enabled.Version != 3 || enabled.Status != "ACTIVE" {
				t.Fatalf("enable = %+v, %v", enabled, err)
			}
			if after := target.read(t); !reflect.DeepEqual(after, enabled) {
				t.Fatalf("enabled state was not persisted: %+v", after)
			}
			// Configuration toggles neither rotate encryption keys nor load secrets.
			var envelope []byte
			var keyVersion string
			if err := fixture.pool.QueryRow(context.Background(), `SELECT secret_envelope, key_version FROM provider_credentials WHERE id = $1`, target.credentialID).Scan(&envelope, &keyVersion); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(envelope, []byte("opaque-test-envelope")) || keyVersion != "encryption-v7" {
				t.Fatal("status update changed Credential envelope or encryption key version")
			}
		})
	}
}

func TestPostgresProviderStatusConcurrentWritersConflict(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			start := make(chan struct{})
			results := make(chan error, 2)
			var workers sync.WaitGroup
			for range 2 {
				workers.Go(func() {
					<-start
					_, err := target.update(context.Background(), "DISABLED", 1)
					results <- err
				})
			}
			close(start)
			workers.Wait()
			close(results)
			var succeeded, conflicted int
			for err := range results {
				switch {
				case err == nil:
					succeeded++
				case errors.Is(err, target.conflict()):
					conflicted++
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
			if succeeded != 1 || conflicted != 1 {
				t.Fatalf("successes = %d, conflicts = %d, want one each", succeeded, conflicted)
			}
			if after := target.read(t); after.Version != 2 || after.Status != "DISABLED" {
				t.Fatalf("final state = %+v", after)
			}
		})
	}
}

func TestPostgresProviderStatusMissingAndOwnershipAreScoped(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			other := newProviderStatusTarget(t, fixture, kind)
			cases := []providerStatusTarget{target, target}
			cases[0].tenantID = ulid.Make().String()
			if kind == "Channel" {
				cases[1].channelID = ulid.Make().String()
			} else {
				cases[1].credentialID = ulid.Make().String()
				wrongParent := target
				wrongParent.channelID = other.channelID
				cases = append(cases, wrongParent)
			}
			for _, missing := range cases {
				if _, err := missing.update(context.Background(), "DISABLED", 1); !errors.Is(err, target.notFound()) {
					t.Fatalf("out-of-scope update error = %v, want not found", err)
				}
			}
			if after := target.read(t); after.Version != 1 || after.Status != "ACTIVE" {
				t.Fatalf("out-of-scope updates mutated target = %+v", after)
			}
		})
	}
}

func TestPostgresProviderStatusCommitFailureRollsBackMutation(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			before := target.read(t)
			recoverCommit := rejectUpdateCommit(t, fixture, target.resourceTable())
			if _, err := target.update(context.Background(), "DISABLED", 1); !errors.Is(err, controlplane.ErrProviderConfigUnavailable) {
				t.Fatalf("commit failure error = %v, want unavailable", err)
			}
			if after := target.read(t); !reflect.DeepEqual(before, after) {
				t.Fatalf("commit failure persisted mutation: before %+v, after %+v", before, after)
			}
			recoverCommit()
			if _, err := target.update(context.Background(), "DISABLED", 1); err != nil {
				t.Fatalf("retry after commit recovery: %v", err)
			}
			if after := target.read(t); after.Status != "DISABLED" || after.Version != 2 || !reflect.DeepEqual(after.Metadata, before.Metadata) {
				t.Fatalf("retry did not persist exactly one transition: %+v", after)
			}
		})
	}
}

func TestPostgresProviderStatusLockIsBoundedAndScoped(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			other := newProviderStatusTarget(t, fixture, kind)
			ctx := context.Background()
			if kind == "Credential" {
				// Distinct Credentials on the same Channel must not serialize on
				// their parent merely because both status requests reference it.
				sibling, err := target.repository.CreateCredential(ctx, controlplane.CredentialCreate{
					TenantID: target.tenantID, ChannelID: target.channelID, Name: "sibling-credential",
					KeyVersion: "encryption-v7", Status: "DISABLED", Weight: 1,
				}, ulid.Make().String(), []byte("opaque-test-envelope"))
				if err != nil {
					t.Fatal(err)
				}
				other.channelID, other.credentialID = target.channelID, sibling.ID
			}
			tx, err := fixture.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			table, id := "channels", target.channelID
			if kind == "Credential" {
				table, id = "provider_credentials", target.credentialID
			}
			if _, err := tx.Exec(ctx, "SELECT id FROM "+table+" WHERE tenant_id = $1 AND id = $2 FOR NO KEY UPDATE", target.tenantID, id); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			started := time.Now()
			go func() {
				_, err := target.update(ctx, "DISABLED", 1)
				result <- err
			}()
			deadline := time.Now().Add(time.Second)
			for {
				var waiting bool
				if err := fixture.pool.QueryRow(ctx, `SELECT EXISTS (
SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'
AND query LIKE $1)`, "-- name: LockOperator"+kind+"Status%").Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("status writer did not enter row lock wait")
				}
				time.Sleep(10 * time.Millisecond)
			}
			otherCtx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if _, err := other.update(otherCtx, "DISABLED", 1); err != nil {
				t.Fatalf("unrelated resource blocked: %v", err)
			}
			// A Channel status lock must also leave its own Credential editable.
			// Foreign key checks use KEY SHARE, compatible with NO KEY UPDATE.
			if kind == "Channel" {
				child := target
				child.kind = "Credential"
				if _, err := child.update(otherCtx, "DISABLED", 1); err != nil {
					t.Fatalf("Channel status lock blocked its Credential: %v", err)
				}
			} else {
				parent := target
				parent.kind = "Channel"
				if _, err := parent.update(otherCtx, "DISABLED", 1); err != nil {
					t.Fatalf("Credential status lock blocked its Channel: %v", err)
				}
			}
			err = <-result
			var pgErr *pgconn.PgError
			if !errors.Is(err, controlplane.ErrProviderConfigUnavailable) || !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
				t.Fatalf("lock timeout = %v, want unavailable/55P03", err)
			}
			if time.Since(started) > 5*time.Second {
				t.Fatal("row lock wait exceeded bound")
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if after := target.read(t); after.Version != 1 || after.Status != "ACTIVE" {
				t.Fatalf("timed-out update mutated target = %+v", after)
			}
		})
	}
}

func TestPostgresProviderStatusCancelledRequestLeavesNoMutation(t *testing.T) {
	for _, kind := range []string{"Channel", "Credential"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			target := newProviderStatusTarget(t, fixture, kind)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := target.update(ctx, "DISABLED", 1); !errors.Is(err, controlplane.ErrProviderConfigUnavailable) || !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled request error = %v", err)
			}
			if after := target.read(t); after.Version != 1 || after.Status != "ACTIVE" {
				t.Fatalf("cancelled request persisted mutation = %+v", after)
			}
			if _, err := target.update(context.Background(), "DISABLED", 1); err != nil {
				t.Fatalf("retry after cancellation: %v", err)
			}
		})
	}
}

func TestPostgresProviderStatusVersionRequiredAtStartup(t *testing.T) {
	fixture := newIntegrationFixture(t)
	channel := newProviderStatusTarget(t, fixture, "Channel")
	credential := channel
	credential.kind = "Credential"
	ctx := context.Background()
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatal(err)
	}
	for _, target := range []providerStatusTarget{channel, credential} {
		assertOperatorRequiresConfigVersion(t, fixture, target.resourceTable())
		if record := target.read(t); record.Version != 1 {
			t.Fatalf("existing %s did not receive initial version: %+v", target.kind, record)
		}
		if _, err := target.update(ctx, "DISABLED", 1); err != nil {
			t.Fatalf("status update after migration: %v", err)
		}
	}
}

type providerStatusTarget struct {
	fixture                                 integrationFixture
	repository                              *OperatorRepository
	kind, tenantID, channelID, credentialID string
}

type providerStatusTestRecord struct {
	Status    string
	Version   int64
	UpdatedAt time.Time
	Metadata  any
}

func newProviderStatusTarget(t *testing.T, fixture integrationFixture, kind string) providerStatusTarget {
	t.Helper()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "https://provider.example.invalid"
	channel, err := repository.CreateChannel(context.Background(), controlplane.ChannelCreate{
		TenantID: fixture.tenantID, Name: "status-channel", Protocol: "OPENAI", BaseURL: &baseURL,
		Status: "ACTIVE", MaxRemoteOperations: 7,
	}, ulid.Make().String())
	if err != nil || channel.ConfigVersion != 1 {
		t.Fatalf("create Channel = %+v, %v", channel, err)
	}
	credential, err := repository.CreateCredential(context.Background(), controlplane.CredentialCreate{
		TenantID: fixture.tenantID, ChannelID: channel.ID, Name: "status-credential", KeyVersion: "encryption-v7",
		Status: "ACTIVE", Priority: 3, Weight: 7,
	}, ulid.Make().String(), []byte("opaque-test-envelope"))
	if err != nil || credential.ConfigVersion != 1 {
		t.Fatalf("create Credential = %+v, %v", credential, err)
	}
	return providerStatusTarget{fixture: fixture, repository: repository, kind: kind, tenantID: fixture.tenantID, channelID: channel.ID, credentialID: credential.ID}
}

func (target providerStatusTarget) update(ctx context.Context, status string, version int64) (providerStatusTestRecord, error) {
	if target.kind == "Channel" {
		record, err := target.repository.UpdateChannelStatus(ctx, controlplane.ChannelStatusUpdate{
			TenantID: target.tenantID, ChannelID: target.channelID, Status: status, ExpectedVersion: version,
			Actor: "integration-operator", Reason: "provider maintenance",
		})
		return channelStatusTestRecord(record), err
	}
	record, err := target.repository.UpdateCredentialStatus(ctx, controlplane.CredentialStatusUpdate{
		TenantID: target.tenantID, ChannelID: target.channelID, CredentialID: target.credentialID, Status: status, ExpectedVersion: version,
		Actor: "integration-operator", Reason: "provider maintenance",
	})
	return credentialStatusTestRecord(record), err
}

func channelStatusTestRecord(record controlplane.ChannelRecord) providerStatusTestRecord {
	result := providerStatusTestRecord{Status: record.Status, Version: record.ConfigVersion, UpdatedAt: record.UpdatedAt}
	record.Status, record.ConfigVersion, record.UpdatedAt = "", 0, time.Time{}
	// Pagination totals describe the result set, not persisted Channel metadata.
	record.TotalCount = 0
	result.Metadata = record
	return result
}

func credentialStatusTestRecord(record controlplane.CredentialRecord) providerStatusTestRecord {
	result := providerStatusTestRecord{Status: record.Status, Version: record.ConfigVersion, UpdatedAt: record.UpdatedAt}
	record.Status, record.ConfigVersion, record.UpdatedAt = "", 0, time.Time{}
	result.Metadata = record
	return result
}

func (target providerStatusTarget) read(t *testing.T) providerStatusTestRecord {
	t.Helper()
	query := controlplane.ListQuery{TenantID: target.tenantID, ParentID: target.channelID, Limit: 20}
	if target.kind == "Channel" {
		records, err := target.repository.ListChannels(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range records {
			if record.ID == target.channelID {
				return channelStatusTestRecord(record)
			}
		}
	} else {
		// The management catalog exposes only the current, active Key. Read
		// the exact internal record to verify disabled history and rollback.
		row, err := target.repository.queries.GetOperatorCredential(context.Background(), postgresdb.GetOperatorCredentialParams{
			TenantID: target.tenantID, ChannelID: target.channelID, ID: target.credentialID,
		})
		if err != nil {
			t.Fatal(err)
		}
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			t.Fatal(err)
		}
		return credentialStatusTestRecord(controlplane.CredentialRecord{
			ID: row.ID, TenantID: row.TenantID, ChannelID: row.ChannelID, Name: row.Name,
			SecretConfigured: row.SecretConfigured, KeyVersion: row.KeyVersion, Status: row.Status, ConfigVersion: row.ConfigVersion,
			Priority: int(row.Priority), Weight: int(row.Weight),
			CreatedAt: createdAt, UpdatedAt: updatedAt,
		})
	}
	t.Fatal("status target missing from catalog")
	return providerStatusTestRecord{}
}

func (target providerStatusTarget) conflict() error {
	if target.kind == "Channel" {
		return controlplane.ErrChannelVersionConflict
	}
	return controlplane.ErrCredentialVersionConflict
}

func (target providerStatusTarget) notFound() error {
	if target.kind == "Channel" {
		return controlplane.ErrChannelNotFound
	}
	return controlplane.ErrCredentialNotFound
}

func (target providerStatusTarget) resourceTable() string {
	if target.kind == "Channel" {
		return "channels"
	}
	return "provider_credentials"
}

// A deferred constraint fails after UPDATE has run, exercising rollback at
// commit without relying on the removed administrative audit tables.
func rejectUpdateCommit(t *testing.T, fixture integrationFixture, table string) func() {
	t.Helper()
	ctx := context.Background()
	if _, err := fixture.pool.Exec(ctx, fmt.Sprintf(`
CREATE FUNCTION reject_test_update_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'injected commit failure'; END; $$;
CREATE CONSTRAINT TRIGGER reject_test_update_commit AFTER UPDATE ON %s
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_test_update_commit();`, table)); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := fixture.pool.Exec(ctx, "DROP TRIGGER reject_test_update_commit ON "+table); err != nil {
			t.Fatal(err)
		}
	}
}

func assertOperatorRequiresConfigVersion(t *testing.T, fixture integrationFixture, table string) {
	t.Helper()
	ctx := context.Background()
	if _, err := fixture.pool.Exec(ctx, "ALTER TABLE "+table+" RENAME COLUMN config_version TO unavailable_config_version"); err != nil {
		t.Fatal(err)
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err == nil {
		t.Fatalf("Operator accepted missing %s config_version", table)
	}
	if _, err := fixture.pool.Exec(ctx, "ALTER TABLE "+table+" RENAME COLUMN unavailable_config_version TO config_version"); err != nil {
		t.Fatal(err)
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatalf("Operator rejected restored %s config_version: %v", table, err)
	}
}
