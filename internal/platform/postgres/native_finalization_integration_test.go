package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresNativeGeminiFinalizationPreservesVariableOutputs(t *testing.T) {
	{
		for _, test := range []struct{ outputs, metadataBytes int }{{0, 0}, {3, 0}, {2, 2 << 20}} {
			outputs := test.outputs
			t.Run(fmt.Sprintf("outputs=%d/metadata=%d", outputs, test.metadataBytes), func(t *testing.T) {
				base := newIntegrationFixture(t)
				seedGeminiCompositionRoute(t, base, "https://gemini.test")
				command := integrationCommand("native-finalization", "native finalization")
				command.CanonicalRequest.Output.Quality = ""
				command.CanonicalRequest.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"native finalization"}]}]}`)}
				created, err := base.module.CreateJob(context.Background(), base.client, command)
				if err != nil {
					t.Fatal(err)
				}
				repository, err := NewExecutionRepository(base.pool, ExecutionRepositoryConfig{})
				if err != nil {
					t.Fatal(err)
				}
				fixture := executionIntegrationFixture{integrationFixture: base, repository: repository, jobID: strings.TrimPrefix(created.Job.ID, "job_"), now: created.Job.UpdatedAt.Add(time.Minute)}
				fixture.work = latestExecutionWork(t, fixture)
				harness := newArtifactIntegrationHarness(t, fixture, nil)
				plan, err := harness.module.Prepare(context.Background(), fixture.work)
				if err != nil {
					t.Fatal(err)
				}
				if plan.Action != execution.PlanSubmit || plan.Attempt.Route.Protocol != "GEMINI" {
					t.Fatalf("unexpected native plan: %+v", plan)
				}
				completion := nativeFinalizationCompletion(t, outputs)
				if test.metadataBytes > 0 {
					var body map[string]any
					if err := json.Unmarshal(completion.NativeResponse.Body, &body); err != nil {
						t.Fatal(err)
					}
					candidate := body["candidates"].([]any)[0].(map[string]any)
					part := candidate["content"].(map[string]any)["parts"].([]any)[0].(map[string]any)
					part["thoughtSignature"] = strings.Repeat("s", test.metadataBytes)
					completion.NativeResponse.Body, err = json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
				}
				submitted, err := harness.module.Submit(context.Background(), plan, &nativeGeminiFinalizationExecutor{Executor: &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}}}, newIntegrationPermitStore())
				if err != nil {
					t.Fatal(err)
				}
				if submitted.Completion == nil || submitted.Completion.Plan.Action != execution.PlanFinalize || len(submitted.Completion.Result.Artifacts) != outputs {
					t.Fatalf("native completion was not durable: %+v", submitted.Completion)
				}

				for call := range 2 {
					result, err := harness.module.Finalize(context.Background(), submitted.Completion.Plan)
					if err != nil || result.JobStatus != job.StatusSucceeded {
						t.Fatalf("finalize %d: %+v %v", call, result, err)
					}
				}
				assertFinalizationFacts(t, fixture, job.StatusSucceeded)
				var expected, available int
				var durable []byte
				err = base.pool.QueryRow(context.Background(), `SELECT j.expected_outputs,
                    (SELECT count(*) FROM artifacts WHERE tenant_id=j.tenant_id AND job_id=j.id AND kind='OUTPUT' AND content_status='AVAILABLE'),
                    a.completion FROM jobs j JOIN attempts a ON a.tenant_id=j.tenant_id AND a.job_id=j.id
                    WHERE j.tenant_id=$1 AND j.id=$2`, base.tenantID, fixture.jobID).Scan(&expected, &available, &durable)
				if err != nil {
					t.Fatal(err)
				}
				if expected != 2 || available != outputs {
					t.Fatalf("frozen outputs=%d available=%d", expected, available)
				}
				var doc durableCompletionDocument
				if err := json.Unmarshal(durable, &doc); err != nil {
					t.Fatal(err)
				}
				if doc.Result == nil || doc.Result.NativeResponse == nil {
					t.Fatal("missing durable native response")
				}
				final, err := doc.Result.NativeResponse.FinalImageCount(available)
				if err != nil || final != outputs {
					t.Fatalf("final images=%d err=%v", final, err)
				}
				if test.metadataBytes > 0 {
					assertNativeThoughtResponsePreserved(t, fixture, completion.NativeResponse, outputs)
				}

			})
		}
	}
}

// Keep the test double's capability identity aligned with the frozen route.
type nativeGeminiFinalizationExecutor struct{ *providerfake.Executor }

func (executor *nativeGeminiFinalizationExecutor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Protocol != "GEMINI" || snapshot.AdapterRevision != "gemini-native/v1" {
		return provider.UnsupportedCapability("provider.protocol", "expected Gemini finalization fixture")
	}
	return provider.LosslessCapability()
}

func nativeFinalizationCompletion(t *testing.T, count int) *provider.Completion {
	t.Helper()
	completion := &provider.Completion{UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: int64(count)}}}
	parts := []any{map[string]any{"text": "native result"}}
	bindings := make([]media.ProtocolImageBinding, 0, count)
	for i := 0; i < count; i++ {
		data := integrationPNG(t, 2, 2, color.RGBA{R: 255, A: 255})
		completion.Outputs = append(completion.Outputs, provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(data))})
		parts = append(parts, map[string]any{"inlineData": map[string]any{"data": "", "mimeType": "image/png"}})
		bindings = append(bindings, media.ProtocolImageBinding{Pointer: fmt.Sprintf("/candidates/0/content/parts/%d/inlineData/data", i+1), Index: i})
	}
	body, err := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": parts}}}, "usageMetadata": map[string]any{"promptTokenCount": 4}})
	if err != nil {
		t.Fatal(err)
	}
	completion.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Body: body, Images: bindings}
	return completion
}
