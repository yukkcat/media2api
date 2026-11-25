package postgres

import (
	"context"
	"fmt"
	"testing"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	objectlocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresManagedCloudCompletionWritesOnlyToSelectedStore(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	defaults := channelpolicy.Media{
		Storage: "S3", StorageProfileID: "environment",
		OutputSaveMode: channelpolicy.SaveManaged, ArtifactURLTTLSeconds: 600,
	}
	var err error
	fixture.repository, err = NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		MediaDefaults: func(context.Context) (channelpolicy.Media, error) { return defaults.Clone(), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	cloud, err := objectlocal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stores := &archiveFlowStores{StagingStore: harness.store, target: cloud}
	processor := newIntegrationArtifactProcessor(t, harness.repository, stores, harness.clock)
	harness.module, err = execution.NewModule(fixture.repository, idgen.NewULIDGenerator(harness.clock), harness.clock, execution.DefaultModuleConfig(), execution.WithCompletionProcessor(processor))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	if p := plan.Attempt.Route.ProcessingPolicy.Media; p.OutputStorage() != "S3" || p.StorageProfileID != "environment" {
		t.Fatalf("unexpected managed store: %+v", p)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted, Completion: integrationCompletion(t),
	}}
	result, err := harness.module.Submit(t.Context(), plan, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatal(err)
	}
	if result.Completion == nil || len(result.Completion.Result.Artifacts) != 2 || executor.SubmissionCount() != 1 {
		t.Fatalf("cloud delivery failed: %+v", result)
	}
	var count int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*)
		FROM artifacts WHERE tenant_id=$1 AND job_id=$2 AND kind='OUTPUT'
		AND store='profile:environment' AND storage_profile_id IS NULL AND content_status='AVAILABLE' AND expires_at IS NULL`,
		fixture.tenantID, fixture.jobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("managed cloud outputs=%d, want 2", count)
	}
	var usesDeploymentConfiguration bool
	if err := fixture.pool.QueryRow(t.Context(), `SELECT
		NOT EXISTS(SELECT 1 FROM object_store_profiles WHERE id='environment')
		AND EXISTS(SELECT 1 FROM attempts WHERE tenant_id=$1 AND job_id=$2
			AND processing_policy_snapshot #>> '{media,storage_profile_id}'='environment' AND storage_profile_id IS NULL)`,
		fixture.tenantID, fixture.jobID).Scan(&usesDeploymentConfiguration); err != nil || !usesDeploymentConfiguration {
		t.Fatalf("environment storage required a persisted profile: usesDeploymentConfiguration=%t err=%v", usesDeploymentConfiguration, err)
	}
}

// Both implementations use independent temporary directories. Only the durable
// store name is mapped; publication, verification, upload and deletion are real.
type archiveFlowStores struct {
	artifactapp.StagingStore
	target artifactapp.StagingStore
}

func (stores *archiveFlowStores) ResolveStore(ctx context.Context, name string) (artifactapp.StagingStore, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch name {
	case "local":
		return stores.StagingStore, nil
	case "profile:environment":
		return stores.target, nil
	default:
		return nil, fmt.Errorf("unknown archive flow store %q", name)
	}
}

func (stores *archiveFlowStores) SelectStore(ctx context.Context, name string, _ artifactapp.StoreOptions) (artifactapp.StagingStore, error) {
	return stores.ResolveStore(ctx, name)
}
