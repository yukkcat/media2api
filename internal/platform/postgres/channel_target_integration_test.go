package postgres

import (
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestPostgresWorkerUsesChannelSelectedAtIntake(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	target, _ := seedExecutionCandidateRoute(t, f, 100, 1)
	ctx := t.Context()
	result, err := f.integrationFixture.module.CreateJob(intake.WithTargetChannel(ctx, target), f.client, integrationCommand("selected-channel", "one image"))
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := databaseID(result.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err = f.pool.QueryRow(ctx, "SELECT payload FROM outbox_events WHERE tenant_id=$1 AND aggregate_id=$2 AND action='EXECUTE'", f.tenantID, jobID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	work, err := scheduling.DecodeWorkItem(payload)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Attempt == nil || plan.Attempt.Route.ChannelID != target {
		t.Fatalf("worker did not select requested channel %s: %+v", target, plan.Attempt)
	}
}

func TestPostgresTargetChannelFilterPrecedesCandidateLimit(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	target, _ := seedExecutionCandidateRoute(t, fixture, 100, 1)
	var revision string
	if err := fixture.pool.QueryRow(t.Context(), "SELECT model_revision_id FROM jobs WHERE tenant_id = $1 AND id = $2", fixture.tenantID, fixture.jobID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	repository, err := NewRoutingRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	query := routing.ChannelCandidateQuery{TenantID: fixture.tenantID, ModelRevisionID: revision, TargetChannelID: target, Limit: 1}
	rows, err := repository.ListChannelCandidates(t.Context(), query)
	if err != nil || len(rows) != 1 || rows[0].ChannelID != target {
		t.Fatalf("target outside first candidate: %+v, %v", rows, err)
	}
	foreign := query
	foreign.TenantID = ulid.Make().String()
	rows, err = repository.ListChannelCandidates(t.Context(), foreign)
	if err != nil || len(rows) != 0 {
		t.Fatalf("cross-tenant candidate: %+v, %v", rows, err)
	}
	if _, err := fixture.pool.Exec(t.Context(), "UPDATE channels SET status = 'DISABLED' WHERE tenant_id = $1 AND id = $2", fixture.tenantID, target); err != nil {
		t.Fatal(err)
	}
	rows, err = repository.ListChannelCandidates(t.Context(), query)
	if err != nil || len(rows) != 0 {
		t.Fatalf("disabled target must not fall back: %+v, %v", rows, err)
	}
}
