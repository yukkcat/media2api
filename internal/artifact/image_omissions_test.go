package artifact

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/testkit"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestImageCompletionUsesEncodedIntentAndRetainsOmissions(t *testing.T) {
	for _, control := range []string{"count", "format", "pixels"} {
		for _, path := range []string{"direct", "legacy-recovery", "handoff-recovery"} {
			t.Run(control+"/"+path, func(t *testing.T) {
				processor, repository, store := newProcessorFixture(t)
				plan := validCompletionPlan()
				plan.Attempt.Route.Protocol = "GEMINI"
				request := &plan.Job.Request
				if control == "count" {
					plan = validMultiOutputPlan()
					plan.Attempt.Route.Protocol = "GEMINI"
					request = &plan.Job.Request
				}
				if control == "format" {
					request.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"jpeg"`)}
				}
				if err := request.BindImageContract("OPENAI"); err != nil {
					t.Fatal(err)
				}
				if control == "pixels" {
					request.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1536, Height: 1024}}
					request.ImageContract.Provenance = nil
				}
				original, _ := json.Marshal(request.ImageContract)
				_, omissions := request.ImageTargetIntent("GEMINI")
				if len(omissions) == 0 {
					t.Fatal("missing omission evidence")
				}
				completion := inlineCompletion(processorTestPNG(t, 3, 2))
				completion.Warnings = []string{"provider warning"}
				completion.ImageExtensions = []media.ImageExtension{{Namespace: "media2api.seedream-images.result", Version: "1.0.0", Value: json.RawMessage(`{"fields":{"usage":{"images":1}},"data":[{"future":false}]}`)}}
				expectedExtensions := media.CloneImageExtensions(completion.ImageExtensions)
				completion.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":""}}]},"finishReason":"STOP"}]}`), Images: []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}}}
				var result media.Result
				if path == "handoff-recovery" {
					handoffRepository := newHandoffMemoryRepository()
					handoffRepository.failRecord = true
					handoffStore := newHandoffObjectStore()
					clock := testkit.NewManualClock(time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC))
					processor = newTestProcessor(t, handoffRepository, handoffStore, clock)
					if _, err := processor.Process(context.Background(), plan, completion); err == nil {
						t.Fatal("expected handoff evidence failure")
					}
					restarted := newTestProcessor(t, handoffRepository, handoffStore, clock)
					processed, err := transferAtRecoveryBoundary(t, context.Background(), restarted, handoffRepository, cloneExecutionPlan(handoffRepository.plan))
					if err != nil {
						t.Fatal(err)
					}
					result = processed.Result
				} else {
					if path == "legacy-recovery" {
						store.failPublishes = 1
						if _, err := processor.Process(context.Background(), plan, completion); err == nil {
							t.Fatal("expected publish failure")
						}
						clock := testkit.NewManualClock(time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC))
						restarted := newTestProcessor(t, repository, store, clock)
						processed, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
						if err != nil {
							t.Fatal(err)
						}
						result = processed.Result
					} else {
						processed, err := processor.Process(context.Background(), plan, completion)
						if err != nil {
							t.Fatal(err)
						}
						result = processed.Result
					}
				}
				if len(result.Artifacts) != 1 || result.Artifacts[0].MediaType != "image/png" || result.Artifacts[0].Width != 3 || result.Artifacts[0].Height != 2 || result.ImageContract == nil || result.ImageContract.Outcome != "complete" {
					t.Fatalf("unexpected completed output: %+v", result)
				}
				if len(result.Warnings) != len(omissions)+1 || result.Warnings[0] != "provider warning" {
					t.Fatalf("warnings lost or duplicated: %v", result.Warnings)
				}
				for _, omission := range omissions {
					if !strings.Contains(strings.Join(result.Warnings, "\n"), omission.Path) || !strings.Contains(strings.Join(result.Warnings, "\n"), omission.Reason) {
						t.Fatalf("missing omission %v in %v", omission, result.Warnings)
					}
				}
				if !reflect.DeepEqual(result.ImageContract.Extensions, expectedExtensions) {
					t.Fatalf("response extensions lost during %s: %+v", path, result.ImageContract.Extensions)
				}
				result.ImageContract.Extensions[0].Value[0] = ' '
				if completion.ImageExtensions[0].Value[0] != '{' {
					t.Fatal("result extensions alias completion")
				}
				after, _ := json.Marshal(plan.Job.Request.ImageContract)
				if !reflect.DeepEqual(original, after) {
					t.Fatal("completion changed the frozen source request")
				}
			})
		}
	}
}

func TestImageCompletionStillChecksRepresentableRequirements(t *testing.T) {
	for _, control := range []string{"count", "format", "pixels"} {
		t.Run(control, func(t *testing.T) {
			processor, _, _ := newProcessorFixture(t)
			plan := validCompletionPlan()
			plan.Attempt.Route.Protocol = "OPENAI"
			if control == "count" {
				plan = validMultiOutputPlan()
				plan.Attempt.Route.Protocol = "OPENAI"
			}
			if control == "format" {
				plan.Job.Request.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"jpeg"`)}
			}
			if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			if control == "pixels" {
				plan.Job.Request.ImageContract.Output.Geometry = &ic.Geometry{Mode: "constrained", Pixels: &ic.Pixels{Width: 1536, Height: 1024}}
				plan.Job.Request.ImageContract.Provenance = nil
			}
			_, err := processor.Process(t.Context(), plan, inlineCompletion(processorTestPNG(t, 3, 2)))
			if control == "pixels" {
				if err != nil {
					t.Fatalf("provider pixel dimensions should not reject completion: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted output that violates an encoded requirement")
			}
		})
	}
}

func TestCustomImageUnmappedCountCompletesAndRecovers(t *testing.T) {
	for _, path := range []string{"direct", "legacy-recovery", "handoff-recovery", "code-direct", "code-legacy-recovery", "code-handoff-recovery"} {
		t.Run(path, func(t *testing.T) {
			processor, repository, store := newProcessorFixture(t)
			plan := validMultiOutputPlan()
			plan.Attempt.Route.Protocol = "CUSTOM"
			plan.Attempt.Route.TemplateRevision = "custom-image/rev-1"
			adapter := ""
			if strings.HasPrefix(path, "code-") {
				adapter = "plugin/seedream-images/1.0.0"
				plan.Attempt.Route.AdapterRevision = adapter
				plan.Attempt.Route.TemplateRevision = ""
			}
			if err := plan.Job.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			completion := inlineCompletion(processorTestPNG(t, 3, 2))
			completion.ImageTarget = &media.ImageTargetEvidence{
				CodecRevision:    plan.Job.Request.ImageCodecRevision,
				TemplateRevision: plan.Attempt.Route.TemplateRevision,
				AdapterRevision:  adapter,
				Output:           ic.Output{Count: ic.Count{Mode: "auto"}},
			}
			completion.Warnings = []string{"省略 output.count：模板不能表达该成图张数约束"}
			var result media.Result
			switch strings.TrimPrefix(path, "code-") {
			case "handoff-recovery":
				handoffRepository := newHandoffMemoryRepository()
				handoffRepository.failRecord = true
				handoffStore := newHandoffObjectStore()
				clock := testkit.NewManualClock(time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC))
				processor = newTestProcessor(t, handoffRepository, handoffStore, clock)
				if _, err := processor.Process(context.Background(), plan, completion); err == nil {
					t.Fatal("expected handoff evidence failure")
				}
				restarted := newTestProcessor(t, handoffRepository, handoffStore, clock)
				processed, err := transferAtRecoveryBoundary(t, context.Background(), restarted, handoffRepository, cloneExecutionPlan(handoffRepository.plan))
				if err != nil {
					t.Fatal(err)
				}
				result = processed.Result
			case "legacy-recovery":
				store.failPublishes = 1
				if _, err := processor.Process(context.Background(), plan, completion); err == nil {
					t.Fatal("expected publish failure")
				}
				clock := testkit.NewManualClock(time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC))
				restarted := newTestProcessor(t, repository, store, clock)
				processed, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
				if err != nil {
					t.Fatal(err)
				}
				result = processed.Result
			default:
				processed, err := processor.Process(context.Background(), plan, completion)
				if err != nil {
					t.Fatal(err)
				}
				result = processed.Result
			}
			if len(result.Artifacts) != 1 || result.ImageContract == nil || result.ImageContract.Outcome != "complete" || result.ImageTarget == nil || result.ImageTarget.Output.Count.Mode != "auto" {
				t.Fatalf("custom image target was lost: %+v", result)
			}
			if !strings.Contains(strings.Join(result.Warnings, "\n"), "output.count") {
				t.Fatalf("missing omission warning: %v", result.Warnings)
			}
		})
	}
}
