package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
)

func TestPostgresNativeGeminiThoughtImagesRemainDurableAndDistinctFromFinalImages(t *testing.T) {
	{
		for _, test := range []struct {
			name       string
			stream     bool
			thoughts   [][]bool
			finalCount int
		}{
			{name: "thought_and_final", thoughts: [][]bool{{true, false}}, finalCount: 1},
			{name: "thought_only", thoughts: [][]bool{{true}}, finalCount: 0},
			{name: "stream_multiple_thought_frames", stream: true, thoughts: [][]bool{{true}, {true}, {false}}, finalCount: 1},
			{name: "stream_two_final_images", stream: true, thoughts: [][]bool{{true}, {false}, {false}}, finalCount: 2},
		} {
			t.Run(test.name, func(t *testing.T) {
				base := newIntegrationFixture(t)
				seedGeminiCompositionRoute(t, base, "https://gemini.test")
				command := integrationCommand("native-thought-finalization", "image with thought previews")
				command.CanonicalRequest.Output.Quality = ""
				command.CanonicalRequest.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Stream: test.stream, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"image with thought previews"}]}]}`)}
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
				completion := nativeThoughtFinalizationCompletion(t, test.thoughts, test.stream, test.finalCount)
				totalArtifacts := len(completion.Outputs)
				submitted, err := harness.module.Submit(context.Background(), plan, &nativeGeminiFinalizationExecutor{Executor: &providerfake.Executor{Submission: provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}}}, newIntegrationPermitStore())
				if err != nil {
					t.Fatal(err)
				}
				if submitted.Completion == nil || submitted.Completion.Plan.Action != execution.PlanFinalize || len(submitted.Completion.Result.Artifacts) != totalArtifacts {
					t.Fatalf("thought and final images were not all materialized: %+v", submitted)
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
				if expected != 2 || available != totalArtifacts {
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
				if err != nil || final != test.finalCount {
					t.Fatalf("final images=%d err=%v", final, err)
				}
				assertNativeThoughtResponsePreserved(t, fixture, completion.NativeResponse, totalArtifacts)

			})
		}
	}
}

func nativeThoughtFinalizationCompletion(t *testing.T, thoughts [][]bool, stream bool, finalCount int) *provider.Completion {
	t.Helper()
	completion := &provider.Completion{UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: int64(finalCount)}}}
	frames := make([]any, 0, len(thoughts))
	var bindings []media.ProtocolImageBinding
	for frameIndex, frameThoughts := range thoughts {
		parts := make([]any, 0, len(frameThoughts))
		for partIndex, thought := range frameThoughts {
			data := integrationPNG(t, 2, 2, color.RGBA{R: byte(50 + len(completion.Outputs)), A: 255})
			index := len(completion.Outputs)
			completion.Outputs = append(completion.Outputs, provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: "image/png", Inline: io.NopCloser(bytes.NewReader(data))})
			parts = append(parts, map[string]any{"thought": thought, "thoughtSignature": fmt.Sprintf("signature-%d", index), "inlineData": map[string]any{"data": "", "mimeType": "image/png"}})
			pointer := fmt.Sprintf("/candidates/0/content/parts/%d/inlineData/data", partIndex)
			if stream {
				pointer = fmt.Sprintf("/%d%s", frameIndex, pointer)
			}
			bindings = append(bindings, media.ProtocolImageBinding{Pointer: pointer, Index: index})
		}
		candidate := map[string]any{"index": 0, "content": map[string]any{"role": "model", "parts": parts}}
		if frameIndex == len(thoughts)-1 {
			candidate["finishReason"] = "STOP"
		}
		frames = append(frames, map[string]any{"candidates": []any{candidate}})
	}
	var envelope any = frames
	if !stream {
		envelope = frames[0]
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	completion.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Stream: stream, Body: body, Images: bindings}
	return completion
}

func assertNativeThoughtResponsePreserved(t *testing.T, fixture executionIntegrationFixture, expected *media.ProtocolPayload, totalArtifacts int) {
	t.Helper()
	var encoded []byte
	if err := fixture.pool.QueryRow(context.Background(), `SELECT completion FROM attempts WHERE tenant_id=$1 AND job_id=$2`, fixture.tenantID, fixture.jobID).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	var durable durableCompletionDocument
	if err := json.Unmarshal(encoded, &durable); err != nil {
		t.Fatal(err)
	}
	if durable.Result == nil || len(durable.Result.Artifacts) != totalArtifacts || durable.Result.NativeResponse == nil {
		t.Fatalf("native media lost during finalization: %+v", durable.Result)
	}
	actual := durable.Result.NativeResponse
	if err := actual.Validate(totalArtifacts); err != nil {
		t.Fatalf("native bindings no longer restore every stored image: %v", err)
	}
	if actual.Protocol != expected.Protocol || actual.Stream != expected.Stream || !reflect.DeepEqual(actual.Images, expected.Images) {
		t.Fatalf("native image bindings changed: got=%+v want=%+v", actual, expected)
	}
	var actualBody, expectedBody any
	if err := json.Unmarshal(actual.Body, &actualBody); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expected.Body, &expectedBody); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actualBody, expectedBody) {
		t.Fatalf("native thought parts or signatures changed: got=%s want=%s", actual.Body, expected.Body)
	}
}
