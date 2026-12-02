package artifact

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestProcessorFrozenTemporaryResultsRemainLocalAcrossRecovery(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	local := newHandoffObjectStore()
	stores := &retentionStoreSelector{StagingStore: local}
	now := time.Date(2026, 8, 30, 13, 10, 0, 0, time.UTC)
	clock := testkit.NewManualClock(now)
	processor := newTestProcessorWithStoreName(t, repository, stores, clock, "local")
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.ArtifactURLTTLSeconds = 600
	hours := 2
	plan.Attempt.Route.ProcessingPolicy.Media.OutputRetentionHours = &hours
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 5, 2))); err == nil {
		t.Fatal("expected injected handoff evidence failure")
	}
	if len(stores.selected) != 1 || stores.selected[0] != "local" || repository.handoff.Outputs[0].Store != "local" {
		t.Fatalf("temporary result reached cloud storage: stores=%v handoff=%+v", stores.selected, repository.handoff.Outputs)
	}
	restarted := newTestProcessorWithStoreName(t, repository, stores, clock, "local")
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatal(err)
	}
	if result.Plan.Action != execution.PlanFinalize || !repository.lastAvailable.ExpiresAt.Equal(clock.Now().Add(2*time.Hour)) {
		t.Fatalf("recovered result lost its frozen lifetime: result=%+v expiry=%v", result.Plan, repository.lastAvailable.ExpiresAt)
	}
}

func TestOutputExpiryUsesRetentionForBothSaveModes(t *testing.T) {
	now := time.Date(2026, 8, 30, 13, 10, 0, 0, time.UTC)
	for _, mode := range []string{channelpolicy.SaveOnDemand, channelpolicy.SaveManaged} {
		for _, hours := range []int{0, 24} {
			plan := validCompletionPlan()
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = mode
			plan.Attempt.Route.ProcessingPolicy.Media.OutputRetentionHours = &hours
			got, err := outputExpiry(plan, now)
			want := time.Time{}
			if hours != 0 {
				want = now.Add(time.Duration(hours) * time.Hour)
			}
			if err != nil || !got.Equal(want) {
				t.Errorf("mode=%s hours=%d: got %v, want %v, err=%v", mode, hours, got, want, err)
			}
		}
	}
}

func TestProcessorFrozenRetainedResultsIgnoreCurrentRetention(t *testing.T) {
	now := time.Date(2026, 8, 30, 13, 10, 0, 0, time.UTC)
	repository := newHandoffMemoryRepository()
	processor := newTestProcessorWithStoreName(t, repository, newHandoffObjectStore(), testkit.NewManualClock(now), "local")
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveManaged
	plan.Attempt.Route.ProcessingPolicy.Media.ArtifactURLTTLSeconds = 600
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if !repository.lastAvailable.ExpiresAt.IsZero() {
		t.Fatalf("current settings expired a retained task: %v", repository.lastAvailable.ExpiresAt)
	}
}

func TestProcessorHonorsLocalStorageOverride(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		t.Run(delivery, func(t *testing.T) {
			repository := newHandoffMemoryRepository()
			stores := &retentionStoreSelector{StagingStore: newHandoffObjectStore()}
			clock := testkit.NewManualClock(time.Date(2026, 8, 30, 13, 10, 0, 0, time.UTC))
			processor := newTestProcessorWithStoreName(t, repository, stores, clock, "local")
			plan := validCompletionPlan()
			plan.Attempt.Route.ProcessingPolicy.Media = channelpolicy.ResolveMedia(channelpolicy.Media{
				Storage: "S3", StorageProfileID: "unavailable-cloud", ArtifactURLTTLSeconds: 600,
			}, channelpolicy.Media{OutputSaveMode: channelpolicy.SaveManaged, Storage: "LOCAL"}, delivery, "URL", "")
			result, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 2, 2)))
			if err != nil {
				t.Fatal(err)
			}
			if result.Plan.Action != execution.PlanFinalize || len(stores.selected) != 1 || stores.selected[0] != "local" {
				t.Fatalf("delivery waited for cloud storage: action=%s stores=%v", result.Plan.Action, stores.selected)
			}
			if repository.handoff.Artifacts[0].Store != "local" || !repository.lastAvailable.ExpiresAt.IsZero() {
				t.Fatal("archive source lost its actual location or retention")
			}
		})
	}
}

func TestProcessorRejectsSnapshotWithoutFrozenRetentionPolicy(t *testing.T) {
	processor, repository, store := newProcessorFixture(t)
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = ""
	if _, err := processor.Process(context.Background(), plan, inlineCompletion(processorTestPNG(t, 2, 2))); err == nil {
		t.Fatal("accepted Attempt without a frozen retention policy")
	}
	if repository.beginCount != 0 || len(store.objects) != 0 {
		t.Fatalf("invalid policy reached processing: begins=%d objects=%d", repository.beginCount, len(store.objects))
	}
}

type retentionStoreSelector struct {
	StagingStore
	selected []string
}

func (store *retentionStoreSelector) SelectStore(_ context.Context, name string, _ StoreOptions) (StagingStore, error) {
	store.selected = append(store.selected, name)
	if name != "local" {
		return nil, errors.New("cloud unavailable")
	}
	return store.StagingStore, nil
}
