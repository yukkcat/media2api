package artifact

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestMetadataOnlyNativeCompletionDurablyFinalizes(t *testing.T) {
	for _, handoff := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "handoff"}[handoff], func(t *testing.T) {
			processor, _, _ := newProcessorFixture(t)
			if handoff {
				processor = newTestProcessor(t, newHandoffMemoryRepository(), newHandoffObjectStore(), testkit.NewManualClock(time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)))
			}
			plan := validCompletionPlan()
			plan.Attempt.Route.Protocol = "GEMINI"
			completion := provider.Completion{NativeResponse: &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":4}}`)}, UsageMeasurements: []media.UsageMeasurement{{Unit: "image", Quantity: 0}}}
			result, err := processor.Process(context.Background(), plan, completion)
			if err != nil {
				t.Fatal(err)
			}
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if len(result.Result.Artifacts) != 0 || !reflect.DeepEqual(result.Result.NativeResponse, completion.NativeResponse) {
				t.Fatalf("native result lost: %+v", result.Result)
			}
			completion.NativeResponse.Body[0] = ' '
			if result.Result.NativeResponse.Body[0] != '{' {
				t.Fatal("durable result aliases provider metadata")
			}
		})
	}
}

func TestNativeCompletionRecoveryRetainsEnvelopeAndAllowsVariableCount(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validMultiOutputPlan()
	plan.Attempt.Route.Protocol = "GEMINI"
	completion := inlineCompletion(processorTestPNG(t, 3, 2))
	completion.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"text":"hello"},{"inlineData":{"data":""}}]},"finishReason":"STOP"}],"modelVersion":"gemini-test"}`), Images: []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/1/inlineData/data", Index: 0}}}
	if _, err := processor.Process(context.Background(), plan, completion); err == nil {
		t.Fatal("expected evidence write failure")
	}
	restarted := newTestProcessor(t, repository, store, clock)
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(result.Result.Artifacts) != 1 || !reflect.DeepEqual(result.Result.NativeResponse, completion.NativeResponse) {
		t.Fatalf("native completion recovery = %+v", result.Result)
	}
	if err := plan.ValidateOutputCount(3, &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[]}`)}, nil); err != nil {
		t.Fatalf("variable count rejected: %v", err)
	}
	if err := plan.ValidateOutputCount(3, nil, nil); err == nil {
		t.Fatal("canonical count constraint lost")
	}
}

func TestLargeNativeMetadataSurvivesCompletionRecovery(t *testing.T) {
	repository := newHandoffMemoryRepository()
	repository.failRecord = true
	store := newHandoffObjectStore()
	clock := testkit.NewManualClock(time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC))
	processor := newTestProcessor(t, repository, store, clock)
	plan := validCompletionPlan()
	plan.Attempt.Route.Protocol = "GEMINI"
	completion := inlineCompletion(processorTestPNG(t, 3, 2))
	signature := strings.Repeat("s", 2<<20)
	completion.NativeResponse = &media.ProtocolPayload{
		Protocol: "GEMINI",
		Body:     json.RawMessage(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + signature + `","inlineData":{"data":""}}]},"finishReason":"STOP"}]}`),
		Images:   []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}},
	}
	if _, err := processor.Process(context.Background(), plan, completion); err == nil {
		t.Fatal("expected evidence write failure")
	}
	restarted := newTestProcessor(t, repository, store, clock)
	result, err := transferAtRecoveryBoundary(t, context.Background(), restarted, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result.Result)
	if err != nil {
		t.Fatal(err)
	}
	var durable media.Result
	if err := json.Unmarshal(encoded, &durable); err != nil {
		t.Fatal(err)
	}
	if err := durable.NativeResponse.Validate(len(durable.Artifacts)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(durable.NativeResponse, completion.NativeResponse) {
		t.Fatal("large native metadata changed during recovery or persistence")
	}
}
