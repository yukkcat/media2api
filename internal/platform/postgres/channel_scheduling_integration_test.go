package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/routing"
)

func TestPostgresChannelCurrentKeyCreationAndActivationCannotFormPool(t *testing.T) {
	f := newIntegrationFixture(t)
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID := ulid.Make().String()
	if _, err := r.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "single Key", Protocol: "FAKE", Status: "ACTIVE", MaxRemoteOperations: 32}, channelID); err != nil {
		t.Fatal(err)
	}
	request := controlplane.CredentialCreate{TenantID: f.tenantID, ChannelID: channelID, Name: "current", Status: "ACTIVE", KeyVersion: "v1", Weight: 1}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := r.CreateCredential(ctx, request, ulid.Make().String(), []byte("sealed"))
			results <- err
		}()
	}
	close(start)
	success, conflict := 0, 0
	for range 2 {
		switch err := <-results; {
		case err == nil:
			success++
		case errors.Is(err, controlplane.ErrCredentialConflict):
			conflict++
		default:
			t.Fatalf("concurrent create: %v", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("create outcomes: success=%d conflict=%d", success, conflict)
	}
	request.Status = "DISABLED"
	historicalID := ulid.Make().String()
	if _, err := r.CreateCredential(ctx, request, historicalID, []byte("old sealed")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpdateCredentialStatus(ctx, controlplane.CredentialStatusUpdate{TenantID: f.tenantID, ChannelID: channelID, CredentialID: historicalID, Status: "ACTIVE", ExpectedVersion: 1}); !errors.Is(err, controlplane.ErrCredentialConflict) {
		t.Fatalf("activating second Key = %v, want conflict", err)
	}
	// The database itself also protects clients bypassing the Operator API.
	_, err = f.pool.Exec(ctx, `UPDATE provider_credentials SET status='ACTIVE' WHERE id=$1`, historicalID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "provider_credentials_one_active_per_channel" {
		t.Fatalf("database guard = %v", err)
	}
	var active int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM provider_credentials WHERE channel_id=$1 AND status='ACTIVE'`, channelID).Scan(&active); err != nil || active != 1 {
		t.Fatalf("active count=%d err=%v", active, err)
	}
}

func TestPostgresChannelCurrentKeyConcurrentActivationCannotFormPool(t *testing.T) {
	f := newIntegrationFixture(t)
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID := ulid.Make().String()
	if _, err := r.CreateChannel(ctx, controlplane.ChannelCreate{TenantID: f.tenantID, Name: "activation", Protocol: "FAKE", Status: "ACTIVE", MaxRemoteOperations: 32}, channelID); err != nil {
		t.Fatal(err)
	}
	ids := []string{ulid.Make().String(), ulid.Make().String()}
	for _, id := range ids {
		if _, err := r.CreateCredential(ctx, controlplane.CredentialCreate{TenantID: f.tenantID, ChannelID: channelID, Name: "historical", Status: "DISABLED", KeyVersion: "v1", Weight: 1}, id, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range ids {
		go func(id string) {
			<-start
			_, err := r.UpdateCredentialStatus(ctx, controlplane.CredentialStatusUpdate{TenantID: f.tenantID, ChannelID: channelID, CredentialID: id, Status: "ACTIVE", ExpectedVersion: 1})
			results <- err
		}(id)
	}
	close(start)
	success, conflict := 0, 0
	for range 2 {
		switch err := <-results; {
		case err == nil:
			success++
		case errors.Is(err, controlplane.ErrCredentialConflict):
			conflict++
		default:
			t.Fatalf("concurrent activation: %v", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("activation outcomes: success=%d conflict=%d", success, conflict)
	}
}

func TestPostgresChannelLimitUpdatePreservesModelRoutingAndAttemptSnapshots(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	r, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	channelID := executionFixtureRouteChannel(t, f, 0)
	priority, weight, limit := 4, 7, 37
	updated, err := r.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: f.tenantID, ChannelID: channelID, ExpectedVersion: 1, Priority: &priority, Weight: &weight, MaxRemoteOperations: &limit})
	if err != nil || updated.Priority != priority || updated.Weight != weight || updated.MaxRemoteOperations != limit {
		t.Fatalf("channel update=%+v err=%v", updated, err)
	}
	// Old independent Key values must not restrict the Channel or choose a key.
	if _, err := f.pool.Exec(ctx, `UPDATE provider_credentials SET priority=999,weight=777 WHERE channel_id=$1`, channelID); err != nil {
		t.Fatal(err)
	}
	reader, err := NewRoutingRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	var revisionID string
	if err := f.pool.QueryRow(ctx, `SELECT model_revision_id FROM jobs WHERE id=$1`, f.jobID).Scan(&revisionID); err != nil {
		t.Fatal(err)
	}
	assertCandidates := func(candidateRevision string, expectedPriority, expectedWeight int) {
		t.Helper()
		channels, err := reader.ListChannelCandidates(ctx, routing.ChannelCandidateQuery{TenantID: f.tenantID, ModelRevisionID: candidateRevision, Limit: 2})
		if err != nil || len(channels) != 1 {
			t.Fatalf("channels=%+v err=%v", channels, err)
		}
		channel := channels[0]
		// Defaults change independently until an explicit sync copies them to
		// current model routes.
		if channel.Priority != expectedPriority || channel.Weight != expectedWeight || channel.MaxChannelRemoteOperations != limit {
			t.Fatalf("candidate=%+v", channel)
		}
		keys, err := reader.ListCredentialCandidates(ctx, routing.CredentialCandidateQuery{TenantID: f.tenantID, ChannelID: channelID, Limit: 2})
		if err != nil || len(keys) != 1 {
			t.Fatalf("current Key=%+v err=%v", keys, err)
		}
	}
	assertCandidates(revisionID, 0, 1)
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil || plan.Attempt == nil {
		t.Fatalf("Prepare=%+v err=%v", plan, err)
	}
	if plan.Attempt.Route.MaxChannelRemoteOperations != 37 {
		t.Fatalf("fresh submit route=%+v", plan.Attempt.Route)
	}
	priority, weight, limit = 1, 9, 61
	if _, err := r.UpdateChannel(ctx, controlplane.ChannelConfigUpdate{TenantID: f.tenantID, ChannelID: channelID, ExpectedVersion: 2, Priority: &priority, Weight: &weight, MaxRemoteOperations: &limit, ApplyRoutingToModels: true}); err != nil {
		t.Fatal(err)
	}
	var activeRevision string
	if err := f.pool.QueryRow(ctx, `SELECT m.active_revision_id FROM public_models m
		JOIN jobs j ON j.tenant_id=m.tenant_id AND j.public_model_id=m.id
		WHERE j.tenant_id=$1 AND j.id=$2`, f.tenantID, f.jobID).Scan(&activeRevision); err != nil {
		t.Fatal(err)
	}
	if activeRevision == revisionID {
		t.Fatal("routing sync did not publish a new model revision")
	}
	assertCandidates(activeRevision, 1, 9)
	assertCandidates(revisionID, 0, 1)
	var frozenChannelLimit int
	if err := f.pool.QueryRow(ctx, `SELECT max_channel_remote_operations FROM attempts WHERE id=$1`, plan.Attempt.ID).Scan(&frozenChannelLimit); err != nil {
		t.Fatal(err)
	}
	if frozenChannelLimit != 37 {
		t.Fatalf("frozen channel limit mutated: %d", frozenChannelLimit)
	}
	resumed, err := f.module.Prepare(ctx, latestExecutionWork(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Attempt == nil || resumed.Attempt.ID != plan.Attempt.ID || resumed.Job.ModelRevisionID != revisionID ||
		!reflect.DeepEqual(resumed.Attempt.Route, plan.Attempt.Route) {
		t.Fatalf("routing sync changed the accepted job snapshot: %+v", resumed)
	}
}
