package postgres

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestPostgresModelActivationSwitchesAdmissionAndPreservesHistory(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	before, err := fixture.module.Prepare(ctx, fixture.work)
	if err != nil || before.Attempt == nil {
		t.Fatalf("prepare historical Attempt: %v", err)
	}
	repository, request := activationFixture(t, fixture, true)
	oldRevision := *request.ExpectedActiveRevisionID
	result, err := repository.ActivateModelRevision(ctx, request)
	if err != nil || result.ActiveRevisionID == nil || *result.ActiveRevisionID != request.ModelRevisionID {
		t.Fatalf("activation = %+v, %v", result, err)
	}
	assertActiveRevision(t, fixture, request.PublicModelID, request.ModelRevisionID)
	var historicalRevision, upstream string
	if err := fixture.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE id = $1`, fixture.jobID).Scan(&historicalRevision); err != nil {
		t.Fatal(err)
	}
	if err := fixture.pool.QueryRow(ctx, `SELECT upstream_model_id FROM attempts WHERE job_id = $1`, fixture.jobID).Scan(&upstream); err != nil {
		t.Fatal(err)
	}
	if historicalRevision != oldRevision || upstream != "fake-image-v1" {
		t.Fatalf("historical identity changed: %s %s", historicalRevision, upstream)
	}
	created, err := fixture.integrationFixture.module.CreateJob(ctx, fixture.client, integrationCommand("activation-new-job", "new revision"))
	if err != nil {
		t.Fatal(err)
	}
	if created.Job.ModelRevisionID != mustPublicID(t, request.ModelRevisionID, idPrefixModelRevision) {
		t.Fatalf("new Job revision = %s", created.Job.ModelRevisionID)
	}
	// A matching same-target command is harmless; a stale retry still conflicts.
	if _, err := repository.ActivateModelRevision(ctx, request); !errors.Is(err, controlplane.ErrModelActivationConflict) {
		t.Fatalf("stale retry = %v", err)
	}
	current := request.ModelRevisionID
	request.ExpectedActiveRevisionID = &current
	noop, err := repository.ActivateModelRevision(ctx, request)
	if err != nil || !reflect.DeepEqual(noop, result) {
		t.Fatalf("no-op = %+v, %v", noop, err)
	}
	assertActiveRevision(t, fixture, request.PublicModelID, request.ModelRevisionID)
}

func TestPostgresModelActivationConcurrentWritersUseCAS(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	repository, request := activationFixture(t, fixture, true)
	start := make(chan struct{})
	results := make(chan error, 2)
	var writers sync.WaitGroup
	for range 2 {
		writers.Go(func() {
			<-start
			_, err := repository.ActivateModelRevision(context.Background(), request)
			results <- err
		})
	}
	close(start)
	writers.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, controlplane.ErrModelActivationConflict):
			conflicts++
		default:
			t.Fatalf("unexpected activation error: %v", err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflicts=%d", success, conflicts)
	}
	assertActiveRevision(t, fixture, request.PublicModelID, request.ModelRevisionID)
}

func TestPostgresModelActivationWaitsForChannelChangesBeforeLockingModel(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	repository, request := activationFixture(t, fixture, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channelChange, err := fixture.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = channelChange.Rollback(context.Background()) }()
	if _, err := channelChange.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 90217))`, request.TenantID); err != nil {
		t.Fatal(err)
	}
	var blockerPID int32
	if err := channelChange.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}
	var channelID string
	if err := channelChange.QueryRow(ctx, `
		SELECT channel.id
		FROM channels AS channel
		JOIN model_revision_routes AS route ON route.tenant_id = channel.tenant_id AND route.channel_id = channel.id
		WHERE route.tenant_id = $1 AND route.model_revision_id = $2
		ORDER BY channel.id LIMIT 1
		FOR NO KEY UPDATE OF channel`, request.TenantID, request.ModelRevisionID).Scan(&channelID); err != nil {
		t.Fatal(err)
	}

	activationDone := make(chan struct{})
	var activationErr error
	go func() {
		defer close(activationDone)
		_, activationErr = repository.ActivateModelRevision(ctx, request)
	}()
	defer func() {
		cancel()
		_ = channelChange.Rollback(context.Background())
		<-activationDone
	}()
	for {
		var waiting bool
		if err := fixture.pool.QueryRow(ctx, `
			SELECT EXISTS (
			    SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))
			)`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("wait for activation to block behind Channel change: %v", err)
		}
		if waiting {
			break
		}
		select {
		case <-activationDone:
			t.Fatalf("activation did not wait for Channel change: %v", activationErr)
		case <-ctx.Done():
			t.Fatalf("activation did not wait for Channel change: %v", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Adapter changes lock a Channel before its Models. Activation must wait
	// at the shared tenant lock without holding the Model they need next.
	if _, err := channelChange.Exec(ctx, `SELECT id FROM public_models WHERE tenant_id = $1 AND id = $2 FOR UPDATE NOWAIT`, request.TenantID, request.PublicModelID); err != nil {
		t.Fatalf("activation locked Public Model before waiting for Channel change: %v", err)
	}
	if err := channelChange.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-activationDone
	if activationErr != nil {
		t.Fatalf("activate after Channel change: %v", activationErr)
	}
	assertActiveRevision(t, fixture, request.PublicModelID, request.ModelRevisionID)
}

func TestPostgresModelActivationRejectsIneligibleTargets(t *testing.T) {
	for _, name := range []string{"missing route", "disabled route", "disabled channel", "retired revision", "disabled model", "other model", "other tenant", "null expectation"} {
		t.Run(name, func(t *testing.T) {
			fixture := newExecutionIntegrationFixture(t)
			repository, request := activationFixture(t, fixture, name != "missing route")
			ctx := context.Background()
			originalModel, originalRevision := request.PublicModelID, *request.ExpectedActiveRevisionID
			want := controlplane.ErrModelRevisionNotReady
			var err error
			switch name {
			case "disabled route":
				_, err = fixture.pool.Exec(ctx, `UPDATE model_revision_routes SET status = 'DISABLED' WHERE model_revision_id = $1`, request.ModelRevisionID)
			case "disabled channel":
				_, err = fixture.pool.Exec(ctx, `UPDATE channels SET status = 'DISABLED' WHERE tenant_id = $1`, request.TenantID)
			case "retired revision":
				_, err = fixture.pool.Exec(ctx, `UPDATE model_revisions SET status = 'RETIRED' WHERE id = $1`, request.ModelRevisionID)
			case "disabled model":
				_, err = fixture.pool.Exec(ctx, `UPDATE public_models SET status = 'DISABLED' WHERE id = $1`, request.PublicModelID)
			case "other model":
				other := ulid.Make().String()
				_, err = fixture.pool.Exec(ctx, `INSERT INTO public_models (id, tenant_id, public_id) VALUES ($1, $2, 'unrelated-model')`, other, request.TenantID)
				request.PublicModelID, request.ExpectedActiveRevisionID = other, nil
				want = controlplane.ErrModelRevisionNotFound
			case "other tenant":
				request.TenantID = ulid.Make().String()
				want = controlplane.ErrPublicModelNotFound
			case "null expectation":
				request.ExpectedActiveRevisionID = nil
				want = controlplane.ErrModelActivationConflict
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := repository.ActivateModelRevision(ctx, request); !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			assertActiveRevision(t, fixture, originalModel, originalRevision)
		})
	}
}

func TestPostgresModelActivationCommitFailureRollsBackAndNullExpectationWorks(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	repository, request := activationFixture(t, fixture, true)
	ctx := context.Background()
	recoverCommit := rejectUpdateCommit(t, fixture.integrationFixture, "public_models")
	if _, err := repository.ActivateModelRevision(ctx, request); err == nil {
		t.Fatal("activation succeeded despite an injected commit failure")
	}
	assertActiveRevision(t, fixture, request.PublicModelID, *request.ExpectedActiveRevisionID)
	recoverCommit()
	if _, err := fixture.pool.Exec(ctx, `UPDATE public_models SET active_revision_id = NULL WHERE id = $1`, request.PublicModelID); err != nil {
		t.Fatal(err)
	}
	request.ExpectedActiveRevisionID = nil
	if _, err := repository.ActivateModelRevision(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertActiveRevision(t, fixture, request.PublicModelID, request.ModelRevisionID)
}

func TestPostgresOperatorRequiresModelRevisionCatalog(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx := context.Background()
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(ctx, `ALTER TABLE model_revisions RENAME TO unavailable_model_revisions`); err != nil {
		t.Fatal(err)
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err == nil {
		t.Fatal("Operator accepted missing model revision catalog")
	}
	if _, err := fixture.pool.Exec(ctx, `ALTER TABLE unavailable_model_revisions RENAME TO model_revisions`); err != nil {
		t.Fatal(err)
	}
	if err := CheckOperatorSchema(ctx, fixture.pool); err != nil {
		t.Fatalf("Operator rejected restored model revision catalog: %v", err)
	}
}

func activationFixture(t *testing.T, fixture executionIntegrationFixture, withRoute bool) (*OperatorRepository, controlplane.ModelRevisionActivation) {
	t.Helper()
	ctx := context.Background()
	var modelID, oldRevision string
	if err := fixture.pool.QueryRow(ctx, `SELECT id, active_revision_id FROM public_models WHERE tenant_id = $1 AND public_id = 'image-pro'`, fixture.tenantID).Scan(&modelID, &oldRevision); err != nil {
		t.Fatal(err)
	}
	newRevision := ulid.Make().String()
	if _, err := fixture.pool.Exec(ctx, `
		INSERT INTO model_revisions (
		    id, tenant_id, public_model_id, revision, status, scheduling_domain_id, capabilities,
		    partial_output_policy
		)
		SELECT $1, tenant_id, public_model_id, revision + 1, status, scheduling_domain_id, capabilities,
		       partial_output_policy
		FROM model_revisions WHERE id = $2`, newRevision, oldRevision); err != nil {
		t.Fatal(err)
	}
	if withRoute {
		if _, err := fixture.pool.Exec(ctx, `
			INSERT INTO model_revision_routes (
			    tenant_id, model_revision_id, channel_id, route_priority, route_weight,
			    upstream_model_id, adapter_revision, template_revision,
			    status
			)
			SELECT tenant_id, $1, channel_id, route_priority, route_weight,
			       'fake-image-v2', adapter_revision, template_revision,
			       status
			FROM model_revision_routes WHERE model_revision_id = $2`, newRevision, oldRevision); err != nil {
			t.Fatal(err)
		}
	}
	repository, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	return repository, controlplane.ModelRevisionActivation{TenantID: fixture.tenantID, PublicModelID: modelID, ModelRevisionID: newRevision, ExpectedActiveRevisionID: &oldRevision, Actor: "operator", Reason: "image configuration verified"}
}

func assertActiveRevision(t *testing.T, fixture executionIntegrationFixture, modelID, expected string) {
	t.Helper()
	var actual string
	if err := fixture.pool.QueryRow(context.Background(), `SELECT active_revision_id FROM public_models WHERE id = $1`, modelID).Scan(&actual); err != nil {
		t.Fatal(err)
	}
	if actual != expected {
		t.Fatalf("active revision = %s, want %s", actual, expected)
	}
}
