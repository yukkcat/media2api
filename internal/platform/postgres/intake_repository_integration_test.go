package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/testkit"
)

const testDatabaseEnvironment = "MEDIA2API_TEST_DATABASE_URL"

var integrationSchemaSequence atomic.Uint64

type integrationFixture struct {
	pool        *pgxpool.Pool
	repository  *IntakeRepository
	module      *intake.Module
	clock       *testkit.ManualClock
	client      intake.AuthenticatedClient
	tenantID    string
	clientToken string
	pepper      []byte
}

func TestPostgresClientKeyAuthentication(t *testing.T) {
	fixture := newIntegrationFixture(t)
	authenticator, err := NewClientKeyAuthenticator(fixture.pool, fixture.pepper)
	if err != nil {
		t.Fatalf("NewClientKeyAuthenticator() error = %v", err)
	}
	client, err := authenticator.Authenticate(context.Background(), fixture.clientToken)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	expected := fixture.client
	expected.ProtocolMode = "ALL"
	expected.AllowedProtocols = []string{}
	if !reflect.DeepEqual(client, expected) {
		t.Fatalf("authenticated Client = %+v, want %+v", client, fixture.client)
	}
	invalid := fixture.clientToken[:len(fixture.clientToken)-1] + "A"
	if invalid == fixture.clientToken {
		invalid = fixture.clientToken[:len(fixture.clientToken)-1] + "B"
	}
	if _, err := authenticator.Authenticate(context.Background(), invalid); !errors.Is(err, clientkey.ErrInvalid) {
		t.Fatalf("invalid Client Key error = %v", err)
	}
}

func TestPostgresConcurrentRequestsWithSameClientKeyCreateDistinctJobs(t *testing.T) {
	fixture := newIntegrationFixture(t)
	command := integrationCommand("idem-pg-concurrent-0001", "one durable image")

	const submissions = 100
	start := make(chan struct{})
	results := make(chan intake.CreateResult, submissions)
	errorsChannel := make(chan error, submissions)
	var workers sync.WaitGroup
	workers.Add(submissions)
	for range submissions {
		go func() {
			defer workers.Done()
			<-start
			result, err := fixture.module.CreateJob(context.Background(), fixture.client, command)
			if err != nil {
				errorsChannel <- err
				return
			}
			results <- result
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	close(errorsChannel)

	for err := range errorsChannel {
		t.Errorf("concurrent CreateJob() error = %v", err)
	}
	seen := 0
	jobIDs := make(map[string]struct{}, submissions)
	for result := range results {
		seen++
		if _, exists := jobIDs[result.Job.ID]; exists {
			t.Errorf("duplicate Job ID %q for independent request", result.Job.ID)
		}
		jobIDs[result.Job.ID] = struct{}{}
	}
	if seen != submissions || len(jobIDs) != submissions {
		t.Fatalf("successful submissions = %d, distinct jobs = %d", seen, len(jobIDs))
	}
	assertIntegrationStats(t, fixture, submissions)
}

func TestPostgresConcurrentDistinctJobsHaveNoKeyPendingLimit(t *testing.T) {
	fixture := newIntegrationFixture(t)

	const submissions = 20
	start := make(chan struct{})
	results := make(chan error, submissions)
	var workers sync.WaitGroup
	workers.Add(submissions)
	for index := range submissions {
		go func() {
			defer workers.Done()
			<-start
			_, err := fixture.module.CreateJob(
				context.Background(),
				fixture.client,
				integrationCommand(fmt.Sprintf("idem-pg-balance-%04d", index), fmt.Sprintf("image %d", index)),
			)
			results <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)

	succeeded := 0
	limited := 0
	for err := range results {
		if err == nil {
			succeeded++
			continue
		}
		var fault *intake.Fault
		if errors.As(err, &fault) && fault.Kind == intake.FaultRateLimited {
			limited++
			continue
		}
		t.Errorf("unexpected CreateJob() error = %v", err)
	}
	if succeeded != submissions || limited != 0 {
		t.Fatalf("succeeded = %d, limited = %d", succeeded, limited)
	}
	assertIntegrationStats(t, fixture, submissions)
}

// Cleanup and Intake must use a compatible row-lock protocol for reusable
// Input Artifacts. If cleanup authorizes deletion first, the acceptance-side
// lock must wait for that decision and then re-check the RETAINED predicate;
// otherwise a Job could link an Artifact after its object has been deleted.
func TestPostgresCleanupLockRejectsNewInputArtifactReference(t *testing.T) {
	fixture := newIntegrationFixture(t)
	artifactID := ulid.Make().String()
	objectKey := "tenants/" + fixture.tenantID + "/inputs/" + artifactID
	now := cleanupIntegrationNow(t, fixture)
	insertCleanupIntegrationArtifact(t, fixture, artifactID, objectKey, now.Add(-time.Hour), now.Add(-2*time.Hour))

	cleanupTx, err := fixture.pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: pgx.ReadWrite})
	if err != nil {
		t.Fatalf("begin cleanup transaction: %v", err)
	}
	cleanupCommitted := false
	defer func() {
		if !cleanupCommitted {
			_ = cleanupTx.Rollback(context.Background())
		}
	}()
	var lockedID string
	if err := cleanupTx.QueryRow(context.Background(), `
SELECT id
FROM artifacts
WHERE tenant_id = $1 AND id = $2
FOR UPDATE`, fixture.tenantID, artifactID).Scan(&lockedID); err != nil {
		t.Fatalf("lock cleanup Artifact: %v", err)
	}
	if lockedID != artifactID {
		t.Fatalf("locked Artifact ID = %q, want %q", lockedID, artifactID)
	}
	if _, err := cleanupTx.Exec(context.Background(), `
UPDATE artifacts
SET retention_status = 'DELETING', version = version + 1, updated_at = clock_timestamp()
WHERE tenant_id = $1 AND id = $2 AND retention_status = 'RETAINED'`, fixture.tenantID, artifactID); err != nil {
		t.Fatalf("authorize cleanup Artifact deletion: %v", err)
	}

	intakeTx, err := fixture.pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		t.Fatalf("begin intake transaction: %v", err)
	}
	intakeDone := make(chan struct {
		rows []postgresdb.LockInputArtifactsRow
		err  error
	}, 1)
	var intakePID int32
	if err := intakeTx.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&intakePID); err != nil {
		_ = intakeTx.Rollback(context.Background())
		t.Fatalf("read intake backend PID: %v", err)
	}
	go func() {
		rows, queryErr := postgresdb.New(intakeTx).LockInputArtifacts(context.Background(), postgresdb.LockInputArtifactsParams{
			TenantID: fixture.tenantID, ArtifactIds: []string{artifactID},
		})
		intakeDone <- struct {
			rows []postgresdb.LockInputArtifactsRow
			err  error
		}{rows: rows, err: queryErr}
	}()
	waitForPostgresRowLock(t, fixture.pool, intakePID)

	if err := cleanupTx.Commit(context.Background()); err != nil {
		_ = intakeTx.Rollback(context.Background())
		t.Fatalf("commit cleanup retention transition: %v", err)
	}
	cleanupCommitted = true

	result := <-intakeDone
	if result.err != nil {
		_ = intakeTx.Rollback(context.Background())
		t.Fatalf("acceptance Artifact lock query: %v", result.err)
	}
	if len(result.rows) != 0 {
		t.Fatalf("acceptance lock returned %d rows after cleanup marked DELETING: %+v", len(result.rows), result.rows)
	}
	if err := intakeTx.Commit(context.Background()); err != nil {
		t.Fatalf("commit rejected intake transaction: %v", err)
	}
}

func waitForPostgresRowLock(t *testing.T, pool *pgxpool.Pool, pid int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var waiting bool
		err := pool.QueryRow(ctx, `
SELECT COALESCE(wait_event_type = 'Lock', false)
FROM pg_stat_activity
WHERE pid = $1`, pid).Scan(&waiting)
		if err == nil && waiting {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("intake transaction did not wait for cleanup row lock (last error: %v)", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPostgresSameClientKeyWithChangedPayloadCreatesNewJob(t *testing.T) {
	fixture := newIntegrationFixture(t)
	first, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand("same-client-key", "first"))
	if err != nil {
		t.Fatalf("first CreateJob() error = %v", err)
	}
	second, err := fixture.module.CreateJob(context.Background(), fixture.client, integrationCommand("same-client-key", "changed"))
	if err != nil {
		t.Fatalf("second CreateJob() error = %v", err)
	}
	if first.Job.ID == second.Job.ID {
		t.Fatalf("same client key reused Job %q", first.Job.ID)
	}
	assertIntegrationStats(t, fixture, 2)
}

func TestPostgresLateWriteFailureRollsBackAcceptanceAndIdempotency(t *testing.T) {
	fixture := newIntegrationFixture(t)
	capture := &acceptanceCaptureRepository{Repository: fixture.repository}
	var databaseNow time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&databaseNow); err != nil {
		t.Fatalf("read database clock for rollback test: %v", err)
	}
	clock := testkit.NewManualClock(databaseNow.UTC())
	module, err := intake.NewModule(capture, idgen.NewULIDGenerator(clock), clock)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	if _, err := module.CreateJob(context.Background(), fixture.client, integrationCommand("idem-pg-rollback-0001", "accepted")); err != nil {
		t.Fatalf("first CreateJob() error = %v", err)
	}

	duplicate := capture.Acceptance()
	if _, err := fixture.repository.CommitAcceptance(context.Background(), duplicate); err == nil {
		t.Fatal("duplicate durable IDs should fail after credit reservation")
	}
	assertIntegrationStats(t, fixture, 1)
}

type acceptanceCaptureRepository struct {
	intake.Repository
	mu         sync.Mutex
	acceptance intake.Acceptance
}

func (r *acceptanceCaptureRepository) CommitAcceptance(ctx context.Context, acceptance intake.Acceptance) (intake.CommitResult, error) {
	r.mu.Lock()
	r.acceptance = acceptance
	r.mu.Unlock()
	return r.Repository.CommitAcceptance(ctx, acceptance)
}

func (r *acceptanceCaptureRepository) Acceptance() intake.Acceptance {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.acceptance
}

func newIntegrationFixture(t *testing.T) integrationFixture {
	t.Helper()
	databaseURL := os.Getenv(testDatabaseEnvironment)
	if databaseURL == "" {
		t.Skipf("%s is not configured", testDatabaseEnvironment)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	baseConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	basePool, err := pgxpool.NewWithConfig(ctx, baseConfig)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	if err := basePool.Ping(ctx); err != nil {
		basePool.Close()
		t.Fatalf("ping test database: %v", err)
	}
	schema := fmt.Sprintf("media2api_test_%d_%d", os.Getpid(), integrationSchemaSequence.Add(1))
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := basePool.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		basePool.Close()
		t.Fatalf("create test schema: %v", err)
	}

	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse isolated database URL: %v", err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	config.MaxConns = 32
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("open isolated test pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _ = basePool.Exec(cleanupCtx, "DROP SCHEMA "+identifier+" CASCADE")
		basePool.Close()
	})
	initializeIntegrationSchema(t, ctx, pool)

	tenantID := ulid.Make().String()
	clientKeyID := ulid.Make().String()
	publicModelID := ulid.Make().String()
	modelRevisionID := ulid.Make().String()
	pepper := bytes.Repeat([]byte{0x5a}, 32)
	generatedKey, err := clientkey.Generate(pepper)
	if err != nil {
		t.Fatalf("generate Client Key: %v", err)
	}
	capabilities, err := json.Marshal(capabilitiesDocument{
		MediaKind:              media.KindImage,
		Operations:             []media.Operation{media.OperationGenerate, media.OperationEdit},
		MaxOutputs:             4,
		MaxInputs:              4,
		MaxWidth:               2048,
		MaxHeight:              2048,
		SupportsMask:           true,
		AllowedAspectRatios:    []string{"1:1", "16:9"},
		AllowedQualities:       []string{"standard", "hd"},
		AllowedProviderOptions: []string{"seed"},
	})
	if err != nil {
		t.Fatalf("encode seed capabilities: %v", err)
	}
	seedStatements := []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO tenants (id, name) VALUES ($1, 'Integration Tenant')", []any{tenantID}},
		{"INSERT INTO client_keys (id, tenant_id, key_prefix, secret_hash) VALUES ($1, $2, $3, $4)", []any{clientKeyID, tenantID, generatedKey.KeyPrefix, generatedKey.SecretHash[:]}},
		{"INSERT INTO public_models (id, tenant_id, public_id) VALUES ($1, $2, 'image-pro')", []any{publicModelID, tenantID}},
		{"INSERT INTO model_revisions (id, tenant_id, public_model_id, revision, scheduling_domain_id, capabilities, partial_output_policy) VALUES ($1, $2, $3, 1, 'm2a:{img:000}', $4, 'REQUIRE_ALL')", []any{modelRevisionID, tenantID, publicModelID, capabilities}},
		{"UPDATE public_models SET active_revision_id = $1 WHERE tenant_id = $2 AND id = $3", []any{modelRevisionID, tenantID, publicModelID}},
		{"INSERT INTO client_key_model_grants (tenant_id, client_key_id, public_model_id) VALUES ($1, $2, $3)", []any{tenantID, clientKeyID, publicModelID}},
	}
	for _, statement := range seedStatements {
		if _, err := pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed integration database: %v", err)
		}
	}
	repository, err := NewIntakeRepository(pool, IntakeRepositoryConfig{
		LockTimeout:      15 * time.Second,
		StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewIntakeRepository() error = %v", err)
	}
	var databaseNow time.Time
	if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&databaseNow); err != nil {
		t.Fatalf("read integration database clock: %v", err)
	}
	clock := testkit.NewManualClock(databaseNow.UTC())
	module, err := intake.NewModule(repository, idgen.NewULIDGenerator(clock), clock)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return integrationFixture{
		pool:       pool,
		repository: repository,
		module:     module,
		clock:      clock,
		client: intake.AuthenticatedClient{
			TenantID:    mustPublicID(t, tenantID, idPrefixTenant),
			ClientKeyID: mustPublicID(t, clientKeyID, idPrefixClientKey),
		},
		tenantID:    tenantID,
		clientToken: generatedKey.Token,
		pepper:      pepper,
	}
}

func initializeIntegrationSchema(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	connection, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire schema initialization connection: %v", err)
	}
	defer connection.Release()
	if err := initializeSchema(ctx, connection); err != nil {
		t.Fatalf("initialize integration schema: %v", err)
	}
}

func integrationCommand(_ string, prompt string) intake.CreateCommand {
	return intake.CreateCommand{
		ClientProtocol: integrationClientProtocolIdentity(),
		CanonicalRequest: media.Request{
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
			Prompt:        prompt,
			Output:        media.OutputOptions{Count: 2, AspectRatio: "1:1", Quality: "standard"},
			ProviderOptions: map[string]json.RawMessage{
				"seed": json.RawMessage("7"),
			},
		},
		Delivery: intake.DeliveryArtifact,
	}
}

func integrationClientProtocolIdentity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "test/v1"}
}

func assertIntegrationStats(t *testing.T, fixture integrationFixture, jobs int64) {
	t.Helper()
	stats, err := postgresdb.New(fixture.pool).IntakeStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Jobs != jobs || stats.Events != jobs || stats.Outbox != jobs {
		t.Fatalf("Intake facts = %+v, want %d complete sets", stats, jobs)
	}
}

func mustPublicID(t *testing.T, raw, prefix string) string {
	t.Helper()
	value, err := publicID(raw, prefix)
	if err != nil {
		t.Fatalf("publicID() error = %v", err)
	}
	return value
}
