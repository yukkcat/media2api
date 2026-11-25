package postgres

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

func TestCustomImageIRComposesWithBuiltinProviders(t *testing.T) {
	for _, protocol := range []string{"OPENAI", "GEMINI"} {
		t.Run(protocol, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			imageBytes := compositionPNG(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				raw, _ := json.Marshal(body)
				if !strings.Contains(string(raw), "A custom template paper boat") {
					t.Errorf("missing prompt: %s", raw)
				}
				w.Header().Set("Content-Type", "application/json")
				encoded := base64.StdEncoding.EncodeToString(imageBytes)
				if protocol == "OPENAI" {
					_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": encoded}}})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": encoded}}}}}}})
				}
			}))
			defer server.Close()
			seed := compositionRouteSeed{ChannelName: "IR test", CredentialName: "IR credential", Protocol: protocol, BaseURL: server.URL, Secret: "test-image-ir-key", UpstreamModel: "gpt-image-1", AdapterRevision: "openai-images-v1"}
			if protocol == "GEMINI" {
				seed.UpstreamModel = "gemini-2.5-flash-image"
				seed.AdapterRevision = "gemini-native/v1"
			}
			keyring := seedCompositionRoute(t, fixture, seed)
			d := customCompositionTemplate(t, "custom-image-ir-v1").Definition()
			d.Request = customin.RequestMapping{Kind: media.KindImage, Operation: media.OperationGenerate, DeliveryPath: "delivery", ImageContract: json.RawMessage(`{"schema_version":"image.request/0.1.0-draft.1","kind":"image","operation":"generate","model":{"$ref":"input.model"},"messages":[{"role":"user","parts":[{"type":"text","text":{"$ref":"input.prompt_text"}}]}],"output":{"count":{"mode":"exact","value":{"$ref":"input.count"}}}}`)}
			compiled, err := customin.Compile(d)
			if err != nil {
				t.Fatal(err)
			}
			run := runCustomClientComposition(t, fixture, keyring, compiled, "custom-image-ir-"+protocol, imageBytes)
			assertCompositionExecution(t, run.Execution, protocol)
			assertCompositionFacts(t, fixture, run.JobID, protocol)
			assertIntermediateStored(t, fixture, run.JobID)
			if calls.Load() != 1 {
				t.Fatalf("supplier calls=%d", calls.Load())
			}
		})
	}
}
