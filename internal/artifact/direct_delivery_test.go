package artifact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestSynchronousImageDeliveryStorageMatrix(t *testing.T) {
	for _, mode := range []string{channelpolicy.SaveOnDemand, channelpolicy.SaveManaged} {
		for _, delivery := range []string{"URL", "BASE64"} {
			for _, source := range []string{"URL", "BASE64"} {
				t.Run(mode+"/"+source+"_to_"+delivery, func(t *testing.T) {
					repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
					processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
					payload := processorTestPNG(t, 2, 3)
					fetcher := &imageFixtureFetcher{content: payload}
					processor.remote = fetcher
					publisher := &transientPublisher{}
					processor.config.TransientOutputs = publisher
					plan := validCompletionPlan()
					plan.Job.ClientProtocol = "OPENAI"
					plan.Job.Request.SynchronousOutput = true
					plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = mode
					plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_" + delivery
					completion := inlineCompletion(payload)
					if source == "URL" {
						completion.Outputs = []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/image?secret=direct-only"}}
					}
					got, err := processor.Process(t.Context(), plan, completion)
					if err != nil {
						t.Fatal(err)
					}
					direct := mode == channelpolicy.SaveOnDemand && source == delivery
					if len(got.Result.Artifacts) != 1 || got.Result.Artifacts[0].External != direct {
						t.Fatalf("result = %+v, want direct=%v", got.Result, direct)
					}
					if direct {
						if len(repo.artifacts) != 0 || len(store.objects) != 0 || store.openCalls != 0 || fetcher.calls != 0 || len(publisher.outputs) != 1 {
							t.Fatalf("direct output touched storage: artifacts=%d objects=%d opens=%d downloads=%d published=%d", len(repo.artifacts), len(store.objects), store.openCalls, fetcher.calls, len(publisher.outputs))
						}
						if source == "BASE64" && publisher.outputs[0].Base64 != base64.StdEncoding.EncodeToString(payload) {
							t.Fatal("direct image bytes changed")
						}
					} else if len(repo.artifacts) != 1 || len(store.objects) == 0 || len(publisher.outputs) != 0 || (source == "URL" && fetcher.calls != 1) {
						t.Fatalf("managed output missing: artifacts=%d objects=%d downloads=%d published=%d", len(repo.artifacts), len(store.objects), fetcher.calls, len(publisher.outputs))
					}
					for _, value := range []any{repo.handoff, got.Result} {
						encoded, err := json.Marshal(value)
						if err != nil || bytes.Contains(encoded, []byte("secret=direct-only")) || bytes.Contains(encoded, []byte(base64.StdEncoding.EncodeToString(payload))) {
							t.Fatal("image source leaked into durable completion")
						}
					}
				})
			}
		}
	}
}

func TestDirectInlineFallbackPreservesConsumedBytes(t *testing.T) {
	repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
	processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
	processor.config.TransientOutputs = &transientPublisher{err: errors.New("receiver disconnected")}
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "OPENAI"
	plan.Job.Request.SynchronousOutput = true
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_BASE64"
	payload := processorTestPNG(t, 4, 5)
	result, err := processor.Process(t.Context(), plan, inlineCompletion(payload))
	if err != nil {
		t.Fatal(err)
	}
	if result.Result.Artifacts[0].External || result.Result.Artifacts[0].SizeBytes != int64(len(payload)) {
		t.Fatal("failed publication did not materialize original image")
	}
	stored := repo.artifactAt(0)
	reader, err := store.Open(t.Context(), stored.ObjectKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Errorf("close artifact reader: %v", err)
		}
	})
	actual, _ := io.ReadAll(reader)
	if !bytes.Equal(actual, payload) {
		t.Fatal("fallback stored a consumed or modified image")
	}
}

func TestDirectInlineRequiresValidBoundedImage(t *testing.T) {
	for _, invalid := range []string{"malformed", "too large", "interrupted read"} {
		t.Run(invalid, func(t *testing.T) {
			repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
			processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
			publisher := &transientPublisher{}
			processor.config.TransientOutputs = publisher
			plan := validCompletionPlan()
			plan.Job.ClientProtocol = "OPENAI"
			plan.Job.Request.SynchronousOutput = true
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
			plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_BASE64"
			payload := []byte("not an image")
			if invalid == "too large" {
				payload = processorTestPNG(t, 2, 3)
				processor.config.MaxObjectBytes = int64(len(payload) - 1)
			}
			completion := inlineCompletion(payload)
			if invalid == "interrupted read" {
				completion.Outputs[0].Inline = io.NopCloser(io.MultiReader(bytes.NewReader(payload), failedOutputReader{io.ErrUnexpectedEOF}))
			}
			_, err := processor.Process(t.Context(), plan, completion)
			if err == nil || len(publisher.outputs) != 0 || len(repo.artifacts) != 1 || repo.handoff == nil {
				t.Fatalf("invalid direct image accepted: err=%v published=%d", err, len(publisher.outputs))
			}
			if invalid != "malformed" && len(store.objects) != 0 {
				t.Fatalf("rejected source left %d staging objects", len(store.objects))
			}
			transfer := cloneExecutionPlan(repo.plan)
			transfer.Action = execution.PlanTransfer
			_, err = transferAtRecoveryBoundary(t, t.Context(), processor, repo, transfer)
			if !errors.Is(err, execution.ErrCompletionTransferIrrecoverable) {
				t.Fatalf("invalid provider output must have a durable terminal failure: %v", err)
			}
		})
	}
}

func TestMixedDirectAndStoredOutputsKeepProviderOrder(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		t.Run(delivery, func(t *testing.T) {
			repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
			processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
			payload := processorTestPNG(t, 2, 3)
			processor.remote = &imageFixtureFetcher{content: payload}
			publisher := &transientPublisher{}
			processor.config.TransientOutputs = publisher
			plan := validCompletionPlan()
			plan.Job.ClientProtocol = "OPENAI"
			plan.Job.Request.SynchronousOutput = true
			plan.Job.ExpectedOutputs, plan.Job.Request.Output.Count = 3, 3
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
			plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_" + delivery
			urlOutput := provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/image"}
			completion := provider.Completion{Outputs: []provider.OutputSource{urlOutput, inlineCompletion(payload).Outputs[0], urlOutput}}
			result, err := processor.Process(t.Context(), plan, completion)
			if err != nil {
				t.Fatal(err)
			}
			for i, output := range result.Result.Artifacts {
				wantDirect := (i != 1) == (delivery == "URL")
				if output.External != wantDirect {
					t.Fatalf("output %d direct=%v want %v", i, output.External, wantDirect)
				}
			}
			if len(result.Result.Artifacts) != 3 || len(repo.artifacts)+len(publisher.outputs) != 3 {
				t.Fatal("mixed outputs lost")
			}
			encoded, _ := json.Marshal(repo.handoff)
			if strings.Contains(string(encoded), "https://cdn") {
				t.Fatal("remote URL persisted")
			}
		})
	}
}

func TestDirectDeliveryMaterializesOnlyWhenImageEncodingChanges(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		for _, format := range []string{"PNG", "JPEG"} {
			t.Run(delivery+"/"+format, func(t *testing.T) {
				repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
				processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
				payload := processorTestPNG(t, 2, 3)
				fetcher := &imageFixtureFetcher{content: payload}
				processor.remote = fetcher
				publisher := &transientPublisher{}
				processor.config.TransientOutputs = publisher
				plan := validCompletionPlan()
				plan.Job.ClientProtocol = "OPENAI"
				plan.Job.Request.SynchronousOutput = true
				policy := &plan.Attempt.Route.ProcessingPolicy.Media
				policy.OutputSaveMode, policy.Delivery, policy.OutputFormat = channelpolicy.SaveOnDemand, "FORCE_"+delivery, format
				completion := inlineCompletion(payload)
				if delivery == "URL" {
					completion.Outputs = []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/image"}}
				}
				result, err := processor.Process(t.Context(), plan, completion)
				if err != nil {
					t.Fatal(err)
				}
				if format == "PNG" {
					if !result.Result.Artifacts[0].External || len(repo.artifacts) != 0 || len(store.objects) != 0 || fetcher.calls != 0 {
						t.Fatal("same image encoding unexpectedly stored")
					}
				} else if result.Result.Artifacts[0].External || result.Result.Artifacts[0].MediaType != "image/jpeg" || len(repo.artifacts) != 1 || len(publisher.outputs) != 0 {
					t.Fatal("changed encoding was not converted and stored")
				}
			})
		}
	}
}
