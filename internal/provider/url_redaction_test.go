package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

const metadataTestPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6CWIAAAAASUVORK5CYII="

func TestSanitizeResponseMetadataRemovesNestedSourcesAndPreservesBindings(t *testing.T) {
	signature := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("opaque-signature", 12)))
	raw, err := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{
			map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": metadataTestPNG}, "thoughtSignature": signature},
			map[string]any{"text": "View https://cdn.example.test/result?secret=private or data:image/png;base64," + metadataTestPNG},
		}}}},
		"extra": map[string]any{
			"preview":     map[string]any{"b64_json": "nested-base64", "base64": "another-base64", "image_bytes": []any{1, 2, 3}},
			"inline_data": map[string]any{"mime_type": "image/png", "data": metadataTestPNG, "label": "thumbnail"},
			"typed":       map[string]any{"media_type": "image/png", "data": metadataTestPNG, "width": 1},
			"uri":         "data:image/png;charset=utf-8;base64," + metadataTestPNG,
			"bare":        metadataTestPNG,
			"flags":       map[string]any{"base64": false, "watermark": true},
			"data":        []any{"ordinary", false, nil},
		},
		"https://cdn.example.test/key?secret=private": "hidden source key",
		"sequence": json.Number("9007199254740993"),
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := SanitizeResponseMetadata(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{metadataTestPNG, "nested-base64", "another-base64", "cdn.example", "secret=private", "data:image"} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatalf("media source remained in durable metadata: %s", forbidden)
		}
	}
	for _, expected := range []string{`"mimeType":"image/png"`, `"mime_type":"image/png"`, `"data":""`, signature, `"label":"thumbnail"`, `"sequence":9007199254740993`, `"data":["ordinary",false,null]`, `"base64":false`} {
		if !bytes.Contains(encoded, []byte(expected)) {
			t.Fatalf("non-media metadata or native binding lost: %s", expected)
		}
	}
	native := &media.ProtocolPayload{Protocol: "GEMINI", Body: encoded, Images: []media.ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}}}
	if err := native.Validate(1); err != nil {
		t.Fatalf("sanitization broke native image bindings: %v", err)
	}
	if !bytes.Contains(raw, []byte(metadataTestPNG)) {
		t.Fatal("sanitization mutated the original provider response")
	}
}

func TestResponseURLRedactionPreservesExplicitPreviewImageBytes(t *testing.T) {
	raw := []byte(`{"b64_json":"` + metadataTestPNG + `","preview":"data:image/png;base64,` + metadataTestPNG + `","url":"https://cdn.example.test/image?signature=private"}`)
	encoded, err := RedactResponseURLs(raw)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("cdn.example")) || !bytes.Contains(encoded, []byte(metadataTestPNG)) || !bytes.Contains(encoded, []byte("data:image/png;base64,")) {
		t.Fatal("URL-only sanitization removed intentionally retained preview bytes")
	}
}

func TestRedactResponseTextRemovesMediaSources(t *testing.T) {
	for _, value := range []string{
		"A cat: https://cdn.example.test/result?signature=private",
		"Image: data:image/png;base64," + metadataTestPNG,
		metadataTestPNG,
	} {
		result := RedactResponseText(value)
		if strings.Contains(result, "cdn.example") || strings.Contains(result, metadataTestPNG) {
			t.Fatal("standalone metadata retained an image source")
		}
	}
	if got := RedactResponseText("A green cat on a red chair"); got != "A green cat on a red chair" {
		t.Fatal("ordinary revised prompt changed")
	}
}

func TestResponseMetadataSanitizationRejectsInvalidJSON(t *testing.T) {
	for _, raw := range []string{`{"data":`, `{"data":[]} {"second":"document"}`} {
		if _, err := SanitizeResponseMetadata([]byte(raw)); err == nil {
			t.Fatal("invalid durable metadata accepted")
		}
	}
}
