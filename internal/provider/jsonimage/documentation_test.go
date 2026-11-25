package jsonimage

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDocumentationRecipesMatchSynchronousWireShapes(t *testing.T) {
	for _, vendor := range []Vendor{Qwen, Seedream, Grok} {
		t.Run(string(vendor), func(t *testing.T) {
			doc := vendor.ProtocolDocumentation()
			if err := doc.Validate(); err != nil {
				t.Fatal(err)
			}
			if len(doc.Models) == 0 || len(doc.Examples) != 3 || len(doc.Operations) != 2 {
				t.Fatal("incomplete image documentation")
			}
			for _, op := range doc.Operations {
				if len(op.Fields) < 10 || len(op.Links) == 0 {
					t.Fatal("missing request/response field documentation")
				}
			}
			for i, example := range doc.Examples {
				payload := example.Request.Body.Payload
				if example.Request.Body.Kind != "json" || example.Request.Headers["Content-Type"] != "application/json" {
					t.Fatal("image examples require JSON")
				}
				s := snapshot(t, vendor, "OPENAI", i)
				projected, err := vendor.project(s.Capability())
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasSuffix(example.Request.Endpoint, projected.path) {
					t.Fatalf("example endpoint differs from executor: %s", example.Request.Endpoint)
				}
				refs := []string{"https://your-image-host.example/reference.png"}
				if i == 2 {
					refs = []string{"https://your-image-host.example/reference-1.png", "https://your-image-host.example/reference-2.png"}
				}
				if i == 0 {
					refs = nil
				}
				vendor.bindImages(&projected, refs)
				for _, key := range []string{"image", "images", "response_format", "sequential_image_generation"} {
					expected, _ := json.Marshal(projected.body[key])
					actual, _ := json.Marshal(payload[key])
					if string(actual) != string(expected) {
						t.Fatalf("%s %s example differs from executor: %s != %s", example.ID, key, actual, expected)
					}
				}
				if vendor == Seedream && payload["n"] != nil {
					t.Fatal("Seedream single image mode must not advertise n")
				}
				if vendor == Grok && i == 1 && payload["aspect_ratio"] != nil {
					t.Fatal("single reference example must omit aspect_ratio")
				}
				if payload["stream"] != nil {
					t.Fatal("basic examples must not enable SSE")
				}
			}
			before, _ := json.Marshal(doc)
			doc.Models[0].Label = "mutated"
			doc.Examples[0].Request.Body.Payload["model"] = "mutated"
			after, _ := json.Marshal(vendor.ProtocolDocumentation())
			if string(before) != string(after) {
				t.Fatal("documentation shares mutable caller state")
			}
		})
	}
}

func TestCreativeEditDocumentationIncludesRequestAndCommonFields(t *testing.T) {
	for _, vendor := range []Vendor{Recraft, Firefly} {
		for _, client := range []bool{false, true} {
			doc := vendor.creativeDocumentation(client)
			if err := doc.Validate(); err != nil {
				t.Fatal(err)
			}
			var fields = make(map[string]string)
			for _, operation := range doc.Operations {
				if operation.ID == "edit" {
					for _, field := range operation.Fields {
						fields[field.Name] = field.Value
					}
				}
			}
			edit := doc.Examples[1]
			if fields["请求地址"] != "POST "+edit.Request.Endpoint {
				t.Fatalf("%s client=%v edit request address is missing or inconsistent", vendor, client)
			}
			if vendor == Recraft {
				if fields["model / prompt / n"] == "" || fields["image_url / strength"] == "" || fields["返回"] == "" {
					t.Fatal("Recraft edit is missing common or reference image fields")
				}
				if fields["size"] != "" {
					t.Fatal("Recraft imageToImage must not advertise generation size")
				}
			} else {
				if fields["modelId / prompt / numVariations / seeds"] == "" || fields["referenceBlobs"] == "" || fields["生命周期与范围"] == "" {
					t.Fatal("Firefly edit is missing common or reference image fields")
				}
				if client && (!strings.Contains(fields["鉴权"], "平台 Key") || !strings.Contains(fields["鉴权"], "仅配置在上游渠道")) {
					t.Fatal("Firefly platform calls must distinguish platform and Adobe credentials")
				}
				if !client && !strings.Contains(fields["鉴权"], "渠道 API Key 填 Adobe S2S access token") {
					t.Fatal("Firefly channel calls must retain upstream credential instructions")
				}
			}
		}
	}
}
