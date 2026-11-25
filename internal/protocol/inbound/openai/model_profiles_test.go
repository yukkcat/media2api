package openaiin

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	openaiout "github.com/yukkcat/media2api/internal/provider/openai"
)

func TestImageHTTPPreservesNewModelSizesAndQualities(t *testing.T) {
	t.Parallel()
	for _, operation := range []media.Operation{media.OperationGenerate, media.OperationEdit} {
		for _, test := range []struct {
			size, quality string
			width, height int
		}{
			{"2048x2048", "xhigh", 2048, 2048},
			{"1200x800", "hd", 1200, 800},
			{"3840x2160", "max", 3840, 2160},
			{"2160x3840", "max", 2160, 3840},
		} {
			t.Run(string(operation)+"/"+test.size+"/"+test.quality, func(t *testing.T) {
				creator := &recordingCreator{result: acceptedJob()}
				options := defaultHandlerOptions()
				options.InputIngress = &editInputManager{}
				controller := editController()
				controller.artifacts[0].URL = "https://cdn.example.test/verified.png"
				handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), options)
				if operation == media.OperationGenerate {
					body := fmt.Sprintf(`{"model":"public-image","prompt":"a lake","size":%q,"quality":%q,"response_format":"url"}`, test.size, test.quality)
					response := performImageCreate(t, handler, "m2a_live_openai", "large-image-job", body)
					if response.Code != http.StatusOK {
						t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
					}
				} else {
					body, contentType := editMultipart(t,
						editField("model", "public-image"), editField("prompt", "a lake"),
						editField("size", test.size), editField("quality", test.quality), editField("response_format", "url"),
						editUpload("image", "reference.png", "image/png", editPNG(t, 2, 2, 20)),
					)
					assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "large-edit-job")), http.StatusOK)
				}
				creator.mu.Lock()
				request, calls := creator.command.CanonicalRequest, creator.calls
				creator.mu.Unlock()
				if calls != 1 || request.Operation != operation || request.PublicModelID != "public-image" || request.Output.Width != test.width || request.Output.Height != test.height || request.Output.Quality != test.quality {
					t.Fatalf("canonical request changed: %+v calls=%d", request, calls)
				}
				if _, exists := request.ProviderOptions["response_format"]; exists {
					t.Fatal("Client URL delivery leaked into upstream provider options")
				}
				snapshot := provider.CapabilitySnapshot{Protocol: "OPENAI", AdapterRevision: openaiout.AdapterRevision, UpstreamModelID: "gpt-image-2.5-sunburst", Request: request}
				if decision := openaiout.PlanSubmission(snapshot); !decision.IsLossless() {
					t.Fatalf("new-model canonical request is not encodable: %+v", decision)
				}
				// The same wire parameters must be encodable regardless of model ID.
				snapshot.UpstreamModelID = "gpt-image-1.5"
				if decision := openaiout.PlanSubmission(snapshot); !decision.IsLossless() {
					t.Fatalf("model name blocked encodable parameters: %+v", decision)
				}
			})
		}
	}
}
