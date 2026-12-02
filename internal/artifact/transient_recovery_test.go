package artifact

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

type transientCommitFailureRepository struct {
	*handoffMemoryRepository
	failCommit bool
}

func (repository *transientCommitFailureRepository) CommitCompletion(ctx context.Context, request CommitRequest) (execution.CompletionProcessingResult, error) {
	if repository.failCommit {
		repository.failCommit = false
		return execution.CompletionProcessingResult{}, errors.New("injected completion commit failure")
	}
	return repository.handoffMemoryRepository.CommitCompletion(ctx, request)
}

func TestTransientCompletionRecoversAfterCommitFailureWithoutRepublishing(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		t.Run(delivery, func(t *testing.T) {
			repository := &transientCommitFailureRepository{handoffMemoryRepository: newHandoffMemoryRepository(), failCommit: true}
			store := newHandoffObjectStore()
			clock := testkit.NewManualClock(time.Now())
			processor := newTestProcessor(t, repository, store, clock)
			receiver := &transientPublisher{}
			processor.config.TransientOutputs = receiver
			plan := validCompletionPlan()
			plan.Job.ClientProtocol = "OPENAI"
			plan.Job.Request.SynchronousOutput = true
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
			plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_" + delivery
			payload := processorTestPNG(t, 2, 3)
			completion := inlineCompletion(payload)
			if delivery == "URL" {
				completion.Outputs = []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/result?secret=ephemeral"}}
			}
			if _, err := processor.Process(t.Context(), plan, completion); err == nil || !strings.Contains(err.Error(), "injected completion commit failure") {
				t.Fatalf("first completion error=%v; want injected commit failure", err)
			}
			if len(receiver.outputs) != 1 || len(repository.handoff.Manifest.ExternalOutputs) != 1 || repository.handoffStatus() == CompletionHandoffCommitted {
				t.Fatal("failure did not leave acknowledged request-local output and pending completion metadata")
			}
			acknowledged := receiver.outputs[0]
			// A worker restart loses provider sources and publisher state. The API
			// request already owns the acknowledged image while awaiting terminal status.
			restarted := newTestProcessor(t, repository, store, clock)
			fetcher := &countingRemoteFetcher{}
			restarted.remote = fetcher
			result, err := transferAtRecoveryBoundary(t, t.Context(), restarted, repository.handoffMemoryRepository, cloneExecutionPlan(repository.plan))
			if err != nil {
				t.Fatalf("recover acknowledged direct completion: %v", err)
			}
			if result.Plan.Action != execution.PlanFinalize || repository.handoffStatus() != CompletionHandoffCommitted || len(result.Result.Artifacts) != 1 ||
				!result.Result.Artifacts[0].External || result.Result.Artifacts[0].ArtifactID != acknowledged.ID {
				t.Fatal("recovery lost the acknowledged output identity")
			}
			if len(receiver.outputs) != 1 || fetcher.calls != 0 || len(repository.artifacts) != 0 || len(store.objects) != 0 || store.openCalls != 0 {
				t.Fatal("recovery republished, fetched, or stored an acknowledged direct image")
			}
			for _, value := range []any{repository.handoff, result.Result} {
				raw, err := json.Marshal(value)
				if err != nil || strings.Contains(string(raw), "secret=ephemeral") || strings.Contains(string(raw), base64.StdEncoding.EncodeToString(payload)) {
					t.Fatal("recovery persisted the direct image source")
				}
			}
		})
	}
}

func TestMixedTransientCompletionRecoversStagingEvidenceWithoutProvider(t *testing.T) {
	repository, store := newHandoffMemoryRepository(), newHandoffObjectStore()
	repository.failRecord = true
	clock := testkit.NewManualClock(time.Now())
	processor := newTestProcessor(t, repository, store, clock)
	receiver := &transientPublisher{}
	processor.config.TransientOutputs = receiver
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "OPENAI"
	plan.Job.Request.SynchronousOutput = true
	plan.Job.ExpectedOutputs, plan.Job.Request.Output.Count = 3, 3
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_URL"
	remote := provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/result?secret=ephemeral"}
	completion := provider.Completion{Outputs: []provider.OutputSource{remote, inlineCompletion(processorTestPNG(t, 4, 5)).Outputs[0], remote}}
	if _, err := processor.Process(t.Context(), plan, completion); err == nil || !strings.Contains(err.Error(), "injected handoff evidence failure") {
		t.Fatalf("first completion error=%v; want injected staging evidence failure", err)
	}
	if len(receiver.outputs) != 2 || len(repository.artifacts) != 1 || repository.handoff.Outputs[0].Evidence != nil {
		t.Fatal("injected failure did not leave expected mixed completion")
	}
	managedID := repository.artifacts[0].ID
	restarted := newTestProcessor(t, repository, store, clock)
	fetcher := &countingRemoteFetcher{}
	restarted.remote = fetcher
	result, err := transferAtRecoveryBoundary(t, t.Context(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatalf("recover mixed completion: %v", err)
	}
	if len(result.Result.Artifacts) != 3 || !result.Result.Artifacts[0].External || result.Result.Artifacts[1].External || !result.Result.Artifacts[2].External ||
		result.Result.Artifacts[0].ArtifactID != receiver.outputs[0].ID || result.Result.Artifacts[1].ArtifactID != managedID || result.Result.Artifacts[2].ArtifactID != receiver.outputs[1].ID {
		t.Fatal("mixed recovery changed provider output order or identities")
	}
	if fetcher.calls != 0 || len(receiver.outputs) != 2 || len(repository.artifacts) != 1 || repository.handoffStatus() != CompletionHandoffCommitted {
		t.Fatal("mixed recovery requested provider data or failed to finish the durable output")
	}
}
