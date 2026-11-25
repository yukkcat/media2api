package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestImageEncodingRejectsUnrepresentableFieldsBeforeHTTP(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{})
	tests := []struct {
		name   string
		mutate func(*provider.CapabilitySnapshot)
		param  string
	}{
		{name: "null option", mutate: func(s *provider.CapabilitySnapshot) {
			s.Request.ProviderOptions = map[string]json.RawMessage{"background": json.RawMessage(`null`)}
		}, param: "provider_options.background"},
		{name: "fractional integer", mutate: func(s *provider.CapabilitySnapshot) {
			s.Request.ProviderOptions = options(map[string]any{"output_compression": 1.5})
		}, param: "provider_options.output_compression"},
		{name: "missing dimension", mutate: func(s *provider.CapabilitySnapshot) {
			s.Request.Output.Width, s.Request.Output.Height = 1200, 0
		}, param: "output.width"},
		{name: "unmapped option", mutate: func(s *provider.CapabilitySnapshot) {
			s.Request.ProviderOptions = options(map[string]any{"invented": true})
		}, param: "provider_options.invented"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			snapshot := testSnapshot(media.OperationGenerate).Capability()
			snapshot.UpstreamModelID = "gpt-image-1.5"
			test.mutate(&snapshot)
			before, _ := json.Marshal(snapshot)
			decision := PlanSubmission(snapshot)
			if decision.IsLossless() || decision.Issue == nil || decision.Issue.Param != test.param || decision.Validate() != nil {
				t.Fatalf("decision = %+v, want unsupported %s", decision, test.param)
			}
			after, _ := json.Marshal(snapshot)
			if string(before) != string(after) {
				t.Fatal("planner modified frozen request")
			}
			if again := PlanSubmission(snapshot); !reflect.DeepEqual(again, decision) {
				t.Fatal("planner is not deterministic")
			}
			execution := testSnapshot(media.OperationGenerate)
			execution.UpstreamModelID, execution.Request = snapshot.UpstreamModelID, snapshot.Request
			result := executor.Submit(context.Background(), execution)
			if result.Disposition != provider.SubmissionNotSent || result.Failure == nil || result.Failure.Param != test.param ||
				result.Failure.Code != provider.UnsupportedProviderCapabilityCode || result.Failure.Stage != provider.ExchangeBeforeRequestWrite || result.Failure.Liability != provider.LiabilityNone {
				t.Fatalf("submission = %+v, failure = %+v", result, result.Failure)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid request reached upstream %d times", calls.Load())
	}
}

func TestGPTImage15AllowsDocumentedGenerateShape(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{0, 0}, {1024, 1024}, {1536, 1024}, {1024, 1536}} {
		for _, quality := range []string{"", "auto", "low", "medium", "high"} {
			snapshot := testSnapshot(media.OperationGenerate).Capability()
			snapshot.UpstreamModelID = "gpt-image-1.5"
			snapshot.Request.Prompt = strings.Repeat("图", 32000)
			snapshot.Request.Output = media.OutputOptions{Count: 10, Width: size[0], Height: size[1], Quality: quality}
			if decision := PlanSubmission(snapshot); !decision.IsLossless() {
				t.Fatalf("output=%+v decision=%+v", snapshot.Request.Output, decision)
			}
		}
	}
	snapshot := testSnapshot(media.OperationGenerate).Capability()
	snapshot.UpstreamModelID = "gpt-image-1.5"
	snapshot.Request.Output = media.OutputOptions{Count: 2, Width: 1536, Height: 1024, Quality: "high"}
	snapshot.Request.ProviderOptions = options(map[string]any{
		"background": "transparent", "output_format": "webp", "output_compression": 50, "moderation": "low", "user": "caller-1",
	})
	if decision := PlanSubmission(snapshot); !decision.IsLossless() {
		t.Fatalf("decision = %+v, want lossless", decision)
	}
	for _, compression := range []int{0, 100} {
		snapshot.Request.ProviderOptions["output_compression"] = options(map[string]any{"n": compression})["n"]
		if decision := PlanSubmission(snapshot); !decision.IsLossless() {
			t.Fatalf("compression %d: %+v", compression, decision)
		}
	}
	// With no explicit format, transparent output uses the upstream PNG default.
	snapshot.Request.ProviderOptions = options(map[string]any{"background": "transparent"})
	if decision := PlanSubmission(snapshot); !decision.IsLossless() {
		t.Fatalf("default transparent png: %+v", decision)
	}
}

func TestGPTImage15RulesDoNotChangeOtherUpstreamModels(t *testing.T) {
	t.Parallel()
	snapshot := testSnapshot(media.OperationGenerate).Capability()
	snapshot.Request.PublicModelID = "gpt-image-1.5"
	snapshot.Request.Output.Count = 11
	for _, model := range []string{"relay/gpt-image-1", "relay/gpt-image-1.5", "gpt-image-1.5-unknown"} {
		snapshot.UpstreamModelID = model
		if decision := PlanSubmission(snapshot); !decision.IsLossless() {
			t.Fatalf("model %s decision = %+v, want generic capability result", model, decision)
		}
	}
}

func options(values map[string]any) map[string]json.RawMessage {
	result := make(map[string]json.RawMessage, len(values))
	for name, value := range values {
		encoded, _ := json.Marshal(value)
		result[name] = encoded
	}
	return result
}

// The upstream response, not the model catalogue, decides whether an encodable
// combination works. Exercise the frozen intermediate request and actual HTTP.
func TestImageModelParameterDecisionsReachUpstream(t *testing.T) {
	t.Parallel()
	for _, model := range []string{"gpt-image-1.5", "gpt-image-2", "dall-e-3", "nano-banana-pro"} {
		for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
			t.Run(model+http.StatusText(status), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					want := map[string]any{"model": model, "prompt": "draw a lake", "n": float64(2), "size": "1200x800", "quality": "hd", "background": "transparent", "output_format": "png", "output_compression": float64(60), "style": "vivid"}
					if !reflect.DeepEqual(body, want) {
						t.Errorf("upstream body = %v, want %v", body, want)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					if status == http.StatusOK {
						_, _ = w.Write([]byte(`{"data":[{"b64_json":"aW1hZ2U="}]}`))
					} else {
						_, _ = w.Write([]byte(`{"error":{"code":"invalid_parameter","message":"supplier rejected this combination"}}`))
					}
				}))
				defer server.Close()
				snapshot := documentedModelSnapshot(model, media.OperationGenerate)
				snapshot.Request.Output = media.OutputOptions{Count: 2, Width: 1200, Height: 800, Quality: "hd"}
				snapshot.Request.CountExplicit = true
				snapshot.Request.ProviderOptions = options(map[string]any{"background": "transparent", "output_format": "png", "output_compression": float64(60), "style": "vivid"})
				if err := snapshot.Request.BindImageContract("OPENAI"); err != nil || snapshot.Request.ImageContract == nil {
					t.Fatalf("bind intermediate request: %v", err)
				}
				result := newTestExecutor(t, server.URL, Config{}).Submit(context.Background(), snapshot)
				if calls.Load() != 1 || result.Disposition == provider.SubmissionNotSent {
					t.Fatalf("local gate blocked upstream: %+v", result)
				}
				if status == http.StatusBadRequest {
					if result.Failure == nil || result.Failure.Code == provider.UnsupportedProviderCapabilityCode || result.Failure.Stage == provider.ExchangeBeforeRequestWrite {
						t.Fatalf("upstream rejection was misclassified: %+v", result)
					}
				} else {
					if result.Disposition != provider.SubmissionCompleted {
						t.Fatalf("upstream success: %+v", result)
					}
					for _, output := range result.Completion.Outputs {
						if output.Inline != nil {
							_ = output.Inline.Close()
						}
					}
				}
			})
		}
	}
}
