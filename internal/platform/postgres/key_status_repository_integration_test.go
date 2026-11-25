package postgres

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresClientKeyStatusTransitionsAreVersioned(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, request := clientKeyStatusFixture(t, fixture)
	before := listedStatusKey(t, repository, request)
	if before.ConfigVersion != 1 {
		t.Fatalf("initial ConfigVersion = %d, want 1", before.ConfigVersion)
	}
	request.Status = "DISABLED"
	request.Reason = "pause traffic"
	disabled, err := repository.SetClientKeyStatus(ctx, request)
	if err != nil {
		t.Fatalf("disable Client Key: %v", err)
	}
	if disabled.Status != "DISABLED" || disabled.ConfigVersion != 2 || disabled.UpdatedAt.Before(before.UpdatedAt) {
		t.Fatalf("disabled key = %+v", disabled)
	}
	if disabled.KeyPrefix != before.KeyPrefix || !reflect.DeepEqual(disabled.AllowedModels, before.AllowedModels) {
		t.Fatalf("disable changed unrelated metadata: before %+v after %+v", before, disabled)
	}
	if listed := listedStatusKey(t, repository, request); !reflect.DeepEqual(listed, disabled) {
		t.Fatalf("list and status projections differ: list %+v, status %+v", listed, disabled)
	}
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authenticator.Authenticate(ctx, fixture.clientToken); !errors.Is(err, clientkey.ErrInvalid) {
		t.Fatalf("disabled token Authenticate error = %v, want ErrInvalid", err)
	}
	// Version is checked before the no-op path, even for the current status.
	if _, err := repository.SetClientKeyStatus(ctx, request); !errors.Is(err, controlplane.ErrClientKeyVersionConflict) {
		t.Fatalf("stale same-state error = %v, want version conflict", err)
	}
	request.ExpectedVersion = 2
	noop, err := repository.SetClientKeyStatus(ctx, request)
	if err != nil || !reflect.DeepEqual(noop, disabled) {
		t.Fatalf("same-state update = %+v, %v, want unchanged record", noop, err)
	}
	if after := listedStatusKey(t, repository, request); !reflect.DeepEqual(after, disabled) {
		t.Fatalf("no-op changed persisted state: %+v", after)
	}

	request.Status = "ACTIVE"
	request.Reason = ""
	enabled, err := repository.SetClientKeyStatus(ctx, request)
	if err != nil || enabled.Status != "ACTIVE" || enabled.ConfigVersion != 3 {
		t.Fatalf("enable = %+v, %v", enabled, err)
	}
	if after := listedStatusKey(t, repository, request); !reflect.DeepEqual(after, enabled) {
		t.Fatalf("enabled key was not persisted: %+v", after)
	}
	if _, err := authenticator.Authenticate(ctx, fixture.clientToken); err != nil {
		t.Fatalf("enabled token Authenticate: %v", err)
	}
}

func TestPostgresClientKeyStatusConcurrentWritersConflict(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, request := clientKeyStatusFixture(t, fixture)
	request.Status = "DISABLED"
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			_, err := repository.SetClientKeyStatus(context.Background(), request)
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
		case errors.Is(err, controlplane.ErrClientKeyVersionConflict):
			conflicted++
		default:
			t.Errorf("unexpected status update error: %v", err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("succeeded = %d, conflicted = %d, want 1 each", succeeded, conflicted)
	}
	if key := listedStatusKey(t, repository, request); key.ConfigVersion != 2 || key.Status != "DISABLED" {
		t.Fatalf("concurrent final key = %+v", key)
	}
}

func TestPostgresClientKeyStatusHidesOtherTenantsAndMissingKeys(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, request := clientKeyStatusFixture(t, fixture)
	for _, test := range []struct{ name, tenant, key string }{
		{"other tenant", ulid.Make().String(), request.ClientKeyID},
		{"missing key", request.TenantID, ulid.Make().String()},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := request
			other.TenantID, other.ClientKeyID = test.tenant, test.key
			other.Status = "DISABLED"
			if _, err := repository.SetClientKeyStatus(context.Background(), other); !errors.Is(err, controlplane.ErrClientKeyNotFound) {
				t.Fatalf("status update error = %v, want not found", err)
			}
		})
	}
	if key := listedStatusKey(t, repository, request); key.ConfigVersion != 1 || key.Status != "ACTIVE" {
		t.Fatalf("unrelated update changed key = %+v", key)
	}
}

func TestPostgresClientKeyStatusCommitFailureRollsBackMutation(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, request := clientKeyStatusFixture(t, fixture)
	before := listedStatusKey(t, repository, request)
	recoverCommit := rejectUpdateCommit(t, fixture, "client_keys")
	request.Status = "DISABLED"
	if _, err := repository.SetClientKeyStatus(ctx, request); !errors.Is(err, controlplane.ErrClientKeyConfigUnavailable) {
		t.Fatalf("commit failure error = %v, want unavailable", err)
	}
	if after := listedStatusKey(t, repository, request); !reflect.DeepEqual(before, after) {
		t.Fatalf("failed commit persisted status mutation: before %+v, after %+v", before, after)
	}
	recoverCommit()
	if _, err := repository.SetClientKeyStatus(ctx, request); err != nil {
		t.Fatalf("retry after commit recovers: %v", err)
	}
	if after := listedStatusKey(t, repository, request); after.Status != "DISABLED" || after.ConfigVersion != 2 {
		t.Fatalf("retry did not persist exactly one transition: %+v", after)
	}
}

func TestPostgresClientKeyStatusVersionIgnoresProviderBudgetActivity(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, request := clientKeyStatusFixture(t, fixture)
	before := listedStatusKey(t, repository, request)
	if _, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand("key-status-budget-0001", "accepted before disable")); err != nil {
		t.Fatalf("create Job: %v", err)
	}
	busy := listedStatusKey(t, repository, request)
	if busy.ConfigVersion != before.ConfigVersion {
		t.Fatalf("budget activity unexpectedly changes configuration version: before %+v after %+v", before, busy)
	}
	request.Status = "DISABLED"
	disabled, err := repository.SetClientKeyStatus(context.Background(), request)
	if err != nil {
		t.Fatalf("budget activity made valid config version stale: %v", err)
	}
	if disabled.ConfigVersion != 2 {
		t.Fatalf("status mutation changed budget state: before %+v after %+v", busy, disabled)
	}
}

func TestPostgresClientKeyStatusLockIsBoundedAndScopedToOneKey(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, request := clientKeyStatusFixture(t, fixture)
	generated, err := clientkey.Generate(fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	other, err := repository.CreateClientKey(ctx, controlplane.ClientKeyCreate{
		TenantID: fixture.tenantID, Status: "ACTIVE",
	}, ulid.Make().String(), generated.KeyPrefix, generated.SecretHash[:], nil)
	if err != nil || other.ConfigVersion != 1 {
		t.Fatalf("create second key = %+v, %v", other, err)
	}
	tx, err := fixture.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT id FROM client_keys WHERE tenant_id = $1 AND id = $2 FOR NO KEY UPDATE`, request.TenantID, request.ClientKeyID); err != nil {
		t.Fatalf("hold Client Key lock: %v", err)
	}
	request.Status = "DISABLED"
	result := make(chan error, 1)
	started := time.Now()
	go func() {
		_, err := repository.SetClientKeyStatus(ctx, request)
		result <- err
	}()
	// Observe the database lock wait before issuing the other-key mutation.
	deadline := time.Now().Add(time.Second)
	for {
		var waiting bool
		if err := fixture.pool.QueryRow(ctx, `SELECT EXISTS (
SELECT 1 FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock'
AND query LIKE '-- name: LockOperatorClientKeyStatus%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("status writer did not enter its row lock wait")
		}
		time.Sleep(10 * time.Millisecond)
	}
	otherRequest := request
	otherRequest.ClientKeyID = other.ID
	otherCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := repository.SetClientKeyStatus(otherCtx, otherRequest); err != nil {
		t.Fatalf("unrelated key blocked by first key lock: %v", err)
	}
	err = <-result
	var pgErr *pgconn.PgError
	if !errors.Is(err, controlplane.ErrClientKeyConfigUnavailable) || !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("row lock timeout = %v, want unavailable with lock timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("row lock wait exceeded bound: %s", elapsed)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if key := listedStatusKey(t, repository, request); key.ConfigVersion != 1 || key.Status != "ACTIVE" {
		t.Fatalf("timed-out mutation changed key = %+v", key)
	}
}

func TestPostgresClientKeyStatusVersionRequiredAtStartup(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatalf("current schema: %v", err)
	}
	assertOperatorRequiresConfigVersion(t, fixture, "client_keys")
}

func TestPostgresClientKeySoftDeletePreservesHistoryAndRejectsNewAuth(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	repository, statusRequest := clientKeyStatusFixture(t, fixture)
	deleteRequest := controlplane.ClientKeyDelete{
		TenantID: statusRequest.TenantID, ClientKeyID: statusRequest.ClientKeyID,
		ExpectedVersion: statusRequest.ExpectedVersion, Actor: statusRequest.Actor,
	}
	if err := repository.DeleteClientKey(ctx, deleteRequest); err != nil {
		t.Fatalf("DeleteClientKey() error = %v", err)
	}
	if err := repository.DeleteClientKey(ctx, deleteRequest); !errors.Is(err, controlplane.ErrClientKeyNotFound) {
		t.Fatalf("repeat deletion error = %v, want not found", err)
	}
	statusUpdate := statusRequest
	statusUpdate.Status = "ACTIVE"
	if _, err := repository.SetClientKeyStatus(ctx, statusUpdate); !errors.Is(err, controlplane.ErrClientKeyNotFound) {
		t.Fatalf("status update on deleted key = %v, want not found", err)
	}
	if _, err := repository.SetClientKeyPolicy(ctx, controlplane.ClientKeyPolicyUpdate{
		TenantID: deleteRequest.TenantID, ClientKeyID: deleteRequest.ClientKeyID, ExpectedVersion: deleteRequest.ExpectedVersion + 1,
	}); !errors.Is(err, controlplane.ErrClientKeyNotFound) {
		t.Fatalf("policy update on deleted key = %v, want not found", err)
	}
	rows, err := repository.ListClientKeys(ctx, controlplane.ListQuery{TenantID: deleteRequest.TenantID, Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("deleted catalog rows = %+v, %v; want empty", rows, err)
	}
	var status string
	var version int64
	var deletedAt *time.Time
	if err := fixture.pool.QueryRow(ctx, `SELECT status, config_version, deleted_at FROM client_keys WHERE tenant_id = $1 AND id = $2`, deleteRequest.TenantID, deleteRequest.ClientKeyID).Scan(&status, &version, &deletedAt); err != nil {
		t.Fatalf("read retired Client Key: %v", err)
	}
	if status != "DISABLED" || version != 2 || deletedAt == nil {
		t.Fatalf("retired Client Key state = status %q version %d deleted_at %v", status, version, deletedAt)
	}
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authenticator.Authenticate(ctx, fixture.clientToken); !errors.Is(err, clientkey.ErrInvalid) {
		t.Fatalf("deleted token Authenticate() error = %v, want invalid", err)
	}
}

func clientKeyStatusFixture(t *testing.T, fixture integrationFixture) (*OperatorRepository, controlplane.ClientKeyStatusUpdate) {
	t.Helper()
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := databaseID(fixture.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	return repository, controlplane.ClientKeyStatusUpdate{
		TenantID: fixture.tenantID, ClientKeyID: keyID, Status: "ACTIVE", ExpectedVersion: 1,
		Actor: "integration-operator", Reason: "status test",
	}
}

func listedStatusKey(t *testing.T, repository *OperatorRepository, request controlplane.ClientKeyStatusUpdate) controlplane.ClientKeyRecord {
	t.Helper()
	keys, err := repository.ListClientKeys(context.Background(), controlplane.ListQuery{TenantID: request.TenantID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if key.ID == request.ClientKeyID {
			return key
		}
	}
	t.Fatal("Client Key missing from list")
	return controlplane.ClientKeyRecord{}
}
