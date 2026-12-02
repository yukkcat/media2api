package artifact

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestOnDemandURLDeliveryAndRecovery(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "mixed"}[mixed], func(t *testing.T) {
			repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
			processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
			fetcher := &imageFixtureFetcher{content: processorTestPNG(t, 2, 3)}
			processor.remote = fetcher
			plan := validCompletionPlan()
			plan.Job.ClientProtocol = "OPENAI"
			m := &plan.Attempt.Route.ProcessingPolicy.Media
			m.OutputSaveMode = channelpolicy.SaveOnDemand
			hours := 24
			m.OutputRetentionHours = &hours
			u := "https://cdn.example.com/result.png?signature=sensitive-link%2Ftest&x=2&x=1"
			c := provider.Completion{Outputs: []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: u}}}
			if mixed {
				plan.Job.ExpectedOutputs, plan.Job.Request.Output.Count = 2, 2
				c.Outputs = append(c.Outputs, inlineCompletion(processorTestPNG(t, 2, 3)).Outputs...)
			}
			got, err := processor.Process(context.Background(), plan, c)
			if err != nil {
				t.Fatal(err)
			}
			if fetcher.calls != 1 || len(repo.artifacts) != len(c.Outputs) || len(got.Result.Artifacts) != len(c.Outputs) || got.Result.Artifacts[0].External || got.Result.Artifacts[0].SizeBytes == 0 {
				t.Fatalf("unexpected materialized result %+v (%d downloads, %d stored)", got.Result, fetcher.calls, len(repo.artifacts))
			}
			if mixed && (got.Result.Artifacts[1].External || got.Result.Artifacts[1].SizeBytes == 0 || got.Result.Artifacts[1].Width != 2) {
				t.Fatal("missing managed second output")
			}
			if !mixed && (store.openCalls == 0 || len(store.objects) == 0) {
				t.Fatal("URL output was not staged and stored")
			}
			for _, v := range []any{repo.handoff, got.Result} {
				b, err := json.Marshal(v)
				if err != nil || strings.Contains(string(b), "sensitive-link") {
					t.Fatal("delivery secret leaked into completion")
				}
			}
			transfer := cloneExecutionPlan(repo.plan)
			transfer.Action = execution.PlanTransfer
			processor.remote = nil
			replayed, err := processor.Transfer(context.Background(), transfer)
			if err != nil || replayed.Result.Artifacts[0].External || replayed.Result.Artifacts[0].ArtifactID != got.Result.Artifacts[0].ArtifactID {
				t.Fatalf("replay = %+v, %v", replayed, err)
			}
		})
	}
}

func TestOnDemandURLDeliveryRejectsUnsupportedImageSubtype(t *testing.T) {
	repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
	processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
	fetcher := &imageFixtureFetcher{content: processorTestPNG(t, 2, 3)}
	processor.remote = fetcher
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "OPENAI"
	m := &plan.Attempt.Route.ProcessingPolicy.Media
	m.OutputSaveMode = channelpolicy.SaveOnDemand
	m.Delivery = "FORCE_URL"
	completion := provider.Completion{Outputs: []provider.OutputSource{{
		Kind:      provider.OutputSourceRemoteURL,
		MediaType: "image/svg+xml",
		URL:       "https://cdn.example.test/result",
	}}}
	_, err := processor.Process(context.Background(), plan, completion)
	if err == nil || fetcher.calls != 1 || len(store.objects) != 0 {
		t.Fatalf("error=%v fetches=%d objects=%d; unsupported subtype must fail validation", err, fetcher.calls, len(store.objects))
	}
}

func TestMalformedRemoteURLFailsWithoutPersistingTheURL(t *testing.T) {
	repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
	processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
	fetcher := &countingRemoteFetcher{}
	processor.remote = fetcher
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "OPENAI"
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	_, err := processor.Process(t.Context(), plan, provider.Completion{Outputs: []provider.OutputSource{{
		Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "broken-link",
	}}})
	b, marshalErr := json.Marshal(repo.handoff)
	if err == nil || fetcher.calls != 1 || len(repo.artifacts) != 1 || len(store.objects) != 0 || marshalErr != nil || strings.Contains(string(b), "broken-link") {
		t.Fatalf("error=%v downloads=%d reservations=%d objects=%d", err, fetcher.calls, len(repo.artifacts), len(store.objects))
	}
}
