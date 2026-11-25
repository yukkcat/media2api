package postgres

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresOutputSaveSettingsRoundTrip(t *testing.T) {
	f := newIntegrationFixture(t)
	store, err := NewSystemSettingsRepository(f.pool, nil, "test-v1")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewSystemSettingsManager(store)
	if err != nil {
		t.Fatal(err)
	}
	current, err := manager.GetSystemSettings(t.Context())
	if err != nil || current.OutputSaveMode != channelpolicy.SaveOnDemand || current.OutputRetentionHours != 0 {
		t.Fatalf("fresh settings: mode=%q hours=%d err=%v", current.OutputSaveMode, current.OutputRetentionHours, err)
	}
	hours := 12
	update := controlplane.SystemSettingsUpdate{ExpectedVersion: current.ConfigVersion, StorageMode: current.StorageMode,
		ResponseDeliveryPolicy: current.ResponseDeliveryPolicy, DefaultOutputFormat: current.DefaultOutputFormat,
		UploadTimeoutSeconds: current.UploadTimeoutSeconds, ArtifactURLTTLSeconds: current.ArtifactURLTTLSeconds,
		OutputSaveMode: channelpolicy.SaveManaged, OutputRetentionHours: &hours}
	saved, err := manager.SaveSystemSettings(t.Context(), update)
	if err != nil || saved.OutputSaveMode != channelpolicy.SaveManaged || saved.OutputRetentionHours != 12 {
		t.Fatalf("saving explicit policy: mode=%q hours=%d err=%v", saved.OutputSaveMode, saved.OutputRetentionHours, err)
	}
	update.ExpectedVersion, update.OutputSaveMode, update.OutputRetentionHours = saved.ConfigVersion, channelpolicy.SaveOnDemand, nil
	update.UploadTimeoutSeconds++
	if _, err := manager.SaveSystemSettings(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	read, err := manager.GetSystemSettings(t.Context())
	if err != nil || read.OutputSaveMode != channelpolicy.SaveOnDemand || read.OutputRetentionHours != saved.OutputRetentionHours || read.UploadTimeoutSeconds != update.UploadTimeoutSeconds {
		t.Fatalf("saving on-demand policy: mode=%q hours=%d timeout=%d err=%v", read.OutputSaveMode, read.OutputRetentionHours, read.UploadTimeoutSeconds, err)
	}
}

func TestPostgresTemporaryRetentionSurvivesSettingsChangeAndPlanReload(t *testing.T) {
	fixture := newExecutionIntegrationFixture(t)
	defaults := channelpolicy.Media{Storage: "LOCAL", OutputSaveMode: channelpolicy.SaveOnDemand, ArtifactURLTTLSeconds: 600}
	var err error
	fixture.repository, err = NewExecutionRepository(fixture.pool, ExecutionRepositoryConfig{
		MediaDefaults: func(context.Context) (channelpolicy.Media, error) { return defaults.Clone(), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(t.Context(), fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	frozen := plan.Attempt.Route.ProcessingPolicy.Media.Clone()
	if frozen.OutputSaveMode != channelpolicy.SaveOnDemand || frozen.ArtifactURLTTLSeconds != 600 || frozen.Storage != "LOCAL" || frozen.StorageProfileID != "" {
		t.Fatalf("temporary retention was not frozen: %+v", frozen)
	}
	defaults.OutputSaveMode = channelpolicy.SaveManaged
	defaults.ArtifactURLTTLSeconds = 60
	restarted, err := execution.NewModule(fixture.repository, idgen.NewULIDGenerator(harness.clock), harness.clock, execution.DefaultModuleConfig())
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := restarted.Prepare(t.Context(), latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Attempt.ID != plan.Attempt.ID || !reflect.DeepEqual(resumed.Attempt.Route.ProcessingPolicy.Media, frozen) {
		t.Fatalf("reloaded task adopted new settings: %+v", resumed.Attempt.Route.ProcessingPolicy.Media)
	}
	executor := &providerfake.Executor{Submission: provider.Submission{
		Disposition: provider.SubmissionCompleted, Completion: integrationCompletion(t),
	}}
	result, err := harness.module.Submit(t.Context(), resumed, executor, newIntegrationPermitStore())
	if err != nil {
		t.Fatal(err)
	}
	if result.Completion == nil || len(result.Completion.Result.Artifacts) != 2 || executor.SubmissionCount() != 1 {
		t.Fatalf("temporary completion failed: %+v", result)
	}
	var count int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM artifacts
		WHERE tenant_id=$1 AND job_id=$2
		AND kind='OUTPUT' AND content_status='AVAILABLE' AND store='local' AND expires_at IS NULL`,
		fixture.tenantID, fixture.jobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("temporary local artifacts with original expiry = %d, want 2", count)
	}
}

func TestPostgresSaveModePersistsExpectedObjectExpiry(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		hours      int
		lifetime   time.Duration
	}{
		{"on-demand-delivery", channelpolicy.SaveOnDemand, 24, 24 * time.Hour},
		{"on-demand-indefinite", channelpolicy.SaveOnDemand, 0, 0},
		{"managed-expiring", channelpolicy.SaveManaged, 24, 24 * time.Hour},
		{"managed-indefinite", channelpolicy.SaveManaged, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExecutionIntegrationFixture(t)
			var err error
			f.repository, err = NewExecutionRepository(f.pool, ExecutionRepositoryConfig{MediaDefaults: func(context.Context) (channelpolicy.Media, error) {
				return channelpolicy.Media{Storage: "LOCAL", OutputSaveMode: tc.mode, OutputRetentionHours: &tc.hours, ArtifactURLTTLSeconds: 600}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			h := newArtifactIntegrationHarness(t, f, nil)
			plan, err := h.module.Prepare(t.Context(), f.work)
			if err != nil {
				t.Fatal(err)
			}
			exec := &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: integrationCompletion(t)}}
			result, err := h.module.Submit(t.Context(), plan, exec, newIntegrationPermitStore())
			if err != nil || result.Completion == nil {
				t.Fatalf("completion: %v", err)
			}
			var expiry *time.Time
			if tc.lifetime > 0 {
				v := h.clock.Now().Add(tc.lifetime)
				expiry = &v
			}
			var count int
			err = f.pool.QueryRow(t.Context(), `SELECT count(*) FROM artifacts WHERE tenant_id=$1 AND job_id=$2
				AND kind='OUTPUT' AND content_status='AVAILABLE' AND store='local' AND expires_at IS NOT DISTINCT FROM $3::timestamptz`, f.tenantID, f.jobID, expiry).Scan(&count)
			if err != nil || count != 2 {
				t.Fatalf("expected two artifacts with the frozen expiry: count=%d err=%v", count, err)
			}
		})
	}
}
