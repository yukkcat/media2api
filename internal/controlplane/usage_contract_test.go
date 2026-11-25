package controlplane

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yukkcat/media2api/sdk/imagecontract"
)

func usageImageRequest(text string) json.RawMessage {
	value := map[string]any{
		"schema_version": imagecontract.RequestVersion, "kind": "image", "operation": "generate", "model": "public-image",
		"messages":   []any{map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": text}}}},
		"generation": map[string]any{"negative_prompt": "", "seed": map[string]any{"mode": "fixed", "value": "18446744073709551615"}},
		"output":     map[string]any{"count": map[string]any{"mode": "exact", "value": 2}, "geometry": map[string]any{"mode": "constrained", "pixels": map[string]any{"width": 2048, "height": 1536}}},
	}
	raw, _ := json.Marshal(value)
	return raw
}

func TestUsageContractProjectsPersistedCoreAndRedactsOpaqueContent(t *testing.T) {
	var request map[string]any
	_ = json.Unmarshal(usageImageRequest(`draw a cat https://private/image?token=hidden-url api_key=hidden-key Bearer hidden-bearer`), &request)
	request["native_request"] = map[string]any{"body": "hidden-native"}
	request["provider_options"] = map[string]any{"secret": "hidden-options"}
	request["assets"] = []any{map[string]any{"id": "input", "media_type": "image/png", "source": map[string]any{"kind": "provider_ref", "provider": "vendor", "scope_id": "hidden-scope", "reference": "hidden-reference", "object_key": "hidden-storage"}}}
	request["extensions"] = []any{map[string]any{"namespace": "vendor.test", "version": "1", "value": map[string]any{"nested": []any{map[string]any{"credential": "hidden-credential", "bytes": "hidden-base64"}}}}}
	raw, _ := json.Marshal(request)
	got := projectUsageContract(raw, false)
	if got == nil || got.Truncated || !json.Valid([]byte(got.Body)) {
		t.Fatalf("projection = %+v", got)
	}
	if strings.Contains(got.Body, "hidden-") || strings.Contains(got.Body, "https://") || strings.Contains(got.Body, "native_request") || strings.Contains(got.Body, "provider_options") || strings.Contains(got.Body, "object_key") {
		t.Fatalf("projection exposed opaque data: %s", got.Body)
	}
	for _, want := range []string{"draw a cat", "18446744073709551615", `"negative_prompt": ""`, `"value": 2`, `"width": 2048`, `"height": 1536`, `"namespace": "vendor.test"`, `"value": "[redacted]"`} {
		if !strings.Contains(got.Body, want) {
			t.Fatalf("projection lost %s: %s", want, got.Body)
		}
	}
	if !strings.Contains(string(raw), "hidden-native") {
		t.Fatal("projection mutated its persisted source")
	}
}

func TestUsageResultDoesNotExposeNativeCompletionOrImageBytes(t *testing.T) {
	raw := []byte(`{"schema_version":"` + imagecontract.ResultVersion + `","kind":"image","outcome":"complete","assets":[{"id":"output","source":{"kind":"artifact","artifact_id":"art_01ARZ3NDEKTSV4RRFFQ69G5FAV"},"media_type":"image/png","pixels":{"width":2048,"height":1536}}],"groups":[{"id":"main","kind":"final","parts":[{"type":"text","text":"data:image/png;base64,hidden-bytes"},{"type":"image","asset_id":"output"}]}],"native_response":{"body":"hidden-native"},"provider_request_id":"provider-request-123","extensions":[{"namespace":"vendor.result","version":"1","value":"hidden-result"}]}`)
	got := projectUsageContract(raw, true)
	if got == nil || got.Truncated || !json.Valid([]byte(got.Body)) || strings.Contains(got.Body, "hidden-") || !strings.Contains(got.Body, "provider-request-123") || !strings.Contains(got.Body, "art_01ARZ3NDEKTSV4RRFFQ69G5FAV") {
		t.Fatalf("result = %+v", got)
	}
}

func TestUsageContractBoundsDisplayAndOmitsMissingOrInvalidDocuments(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("null"), []byte("[]"), []byte("{}"), []byte(`{"kind":"video","schema_version":"` + imagecontract.RequestVersion + `"}`), []byte("broken"), []byte(strings.Repeat("x", imagecontract.MaxDocumentBytes+1))} {
		if got := projectUsageContract(raw, false); got != nil {
			t.Fatalf("invalid document projected: %+v", got)
		}
	}
	got := projectUsageContract(usageImageRequest(strings.Repeat("图片", 20_000)), false)
	if got == nil || !got.Truncated || len(got.Body) > maxUsageContractBody || !utf8.ValidString(got.Body) {
		t.Fatalf("large display = %+v", got)
	}
	if got := projectUsageContract(usageImageRequest("draw"), true); got != nil {
		t.Fatal("request was exposed as a result")
	}
}
