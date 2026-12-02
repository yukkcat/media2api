package artifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestUnifiedAsyncOnDemandURLCompletionMaterializesWithoutPersistingSourceURL(t *testing.T) {
	repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
	processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
	fetcher := &imageFixtureFetcher{content: processorTestPNG(t, 2, 3)}
	processor.remote = fetcher
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "UNIFIED_ASYNC"
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_URL"
	completion := provider.Completion{Outputs: []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://images.example.test/upstream.png?signature=opaque"}}}
	result, err := processor.Process(t.Context(), plan, completion)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Result.Artifacts) != 1 || result.Result.Artifacts[0].External || result.Result.Artifacts[0].SizeBytes == 0 || len(store.objects) == 0 || store.openCalls == 0 || fetcher.calls != 1 || len(repo.artifacts) != 1 {
		t.Fatalf("expected materialized completion, got %+v, %d fetches, %d objects and %d artifacts", result.Result.Artifacts, fetcher.calls, len(store.objects), len(repo.artifacts))
	}
	for _, value := range []any{repo.handoff, result.Result} {
		raw, err := json.Marshal(value)
		if err != nil || bytes.Contains(raw, []byte("signature=opaque")) {
			t.Fatal("upstream URL entered durable or returned completion data")
		}
	}
}

type transientPublisher struct {
	outputs []provider.TransientOutputDescriptor
	err     error
}

func (p *transientPublisher) PublishTransientOutput(_ context.Context, _ provider.ExecutionSnapshot, output provider.TransientOutputDescriptor) error {
	p.outputs = append(p.outputs, output)
	return p.err
}

func TestTransientOutputSplitAndFallback(t *testing.T) {
	plan := validCompletionPlan()
	plan.Job.ClientProtocol = "OPENAI"
	plan.Job.Request.SynchronousOutput = true
	plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
	plan.Attempt.Route.ProcessingPolicy.Media.Delivery = "FORCE_URL"
	completion := provider.Completion{Outputs: []provider.OutputSource{
		{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/a?secret=one"},
		{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader([]byte("inline")))},
		{Kind: provider.OutputSourceRemoteURL, MediaType: "image/jpeg", URL: "https://cdn.example.test/b?secret=two"},
	}}
	publisher := &transientPublisher{}
	processor := &Processor{config: ProcessorConfig{TransientOutputs: publisher}}
	manifest, managed, err := processor.prepareCompletionOutputs(t.Context(), plan, completion)
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != 1 || len(manifest.ExternalOutputs) != 2 || len(publisher.outputs) != 2 || manifest.ExternalOutputs[0].Position != 0 || manifest.ExternalOutputs[1].Position != 2 {
		t.Fatalf("unexpected split: managed=%d external=%+v published=%d", len(managed), manifest.ExternalOutputs, len(publisher.outputs))
	}
	encoded, err := json.Marshal(manifest)
	if err != nil || bytes.Contains(encoded, []byte("secret")) {
		t.Fatal("manifest contains source URL")
	}
	publisher.err = errors.New("publisher unavailable")
	manifest, managed, err = processor.prepareCompletionOutputs(t.Context(), plan, completion)
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != len(completion.Outputs) || len(manifest.ExternalOutputs) != 0 {
		t.Fatal("publication failure did not fall back to managed outputs")
	}
}

type imageFixtureFetcher struct {
	content []byte
	calls   int
}

func (f *imageFixtureFetcher) Open(context.Context, string) (artifactfetch.Result, error) {
	f.calls++
	return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(f.content)), MediaType: http.DetectContentType(f.content), ContentLength: int64(len(f.content))}, nil
}

func TestOnDemandProviderFormatDoesNotBypassURLMaterialization(t *testing.T) {
	for _, format := range []string{"NONE", "JPEG"} {
		t.Run("OPENAI/"+format, func(t *testing.T) {
			repo, store := newHandoffMemoryRepository(), newHandoffObjectStore()
			processor := newTestProcessor(t, repo, store, testkit.NewManualClock(time.Now()))
			fetcher := &imageFixtureFetcher{content: processorTestPNG(t, 2, 3)}
			processor.remote = fetcher
			plan := validCompletionPlan()
			plan.Job.ClientProtocol = "OPENAI"
			plan.Attempt.Route.Protocol = "OPENAI"
			plan.Attempt.Route.ProcessingPolicy.Media.OutputSaveMode = channelpolicy.SaveOnDemand
			plan.Attempt.Route.ProcessingPolicy.Media.OutputFormat = format
			r := &plan.Job.Request
			r.Output.Width, r.Output.Height = 1024, 1024
			if format == "JPEG" {
				r.Output.Width, r.Output.Height = 2, 3
			}
			r.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"jpeg"`)}
			if err := r.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			if format == "NONE" && r.ImageContract != nil {
				mime := "image/png"
				r.ImageContract.Output.MediaType = &mime
			}
			completion := provider.Completion{Outputs: []provider.OutputSource{{Kind: provider.OutputSourceRemoteURL, MediaType: "image/png", URL: "https://cdn.example.test/image"}}}
			got, err := processor.Process(t.Context(), plan, completion)
			if err != nil {
				t.Fatal(err)
			}
			a := got.Result.Artifacts[0]
			if format == "NONE" {
				if a.External || a.MediaType != "image/png" || a.Width != 2 || a.Height != 3 || a.SizeBytes < 1 || len(store.objects) == 0 || fetcher.calls != 1 {
					t.Fatal("URL output was not fetched, validated, and stored")
				}
			} else if a.External || a.MediaType != "image/jpeg" || a.Width != 2 || a.Height != 3 || a.SizeBytes < 1 || len(store.objects) == 0 || fetcher.calls != 1 {
				t.Fatal("local JPEG conversion did not fetch and save the converted image")
			}
		})
	}
}
