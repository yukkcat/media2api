package imagepreview

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPreviewValidatesOriginalBuiltInJSONBeforeMapping(t *testing.T) {
	for _, test := range []struct {
		name, protocol, request string
	}{
		{"openai response enum", "OPENAI", `{"prompt":"cat","response_format":"garbage"}`},
		{"openai null count", "OPENAI", `{"prompt":"cat","n":null}`},
		{"openai null quality", "OPENAI", `{"prompt":"cat","quality":null}`},
		{"openai null model", "OPENAI", `{"prompt":"cat","model":null}`},
		{"openai empty model", "OPENAI", `{"prompt":"cat","model":""}`},
		{"openai fractional count", "OPENAI", `{"prompt":"cat","n":1.5}`},
		{"openai zero count", "OPENAI", `{"prompt":"cat","n":0}`},
		{"openai excessive count", "OPENAI", `{"prompt":"cat","n":101}`},
		{"openai compression range", "OPENAI", `{"prompt":"cat","output_compression":101}`},
		{"openai style enum", "OPENAI", `{"prompt":"cat","style":"bright"}`},
		{"openai background enum", "OPENAI", `{"prompt":"cat","background":"white"}`},
		{"gemini invalid ratio", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"imageConfig":{"aspectRatio":"bogus"}}}`},
		{"gemini invalid resolution", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"imageConfig":{"imageSize":"8K"}}}`},
		{"gemini oversized text", "GEMINI", `{"contents":[{"parts":[{"text":"` + strings.Repeat("x", 32001) + `"}]}]}`},
		{"openai unknown field", "OPENAI", `{"prompt":"cat","unknown":true}`},
		{"openai oversized user", "OPENAI", `{"prompt":"cat","user":"` + strings.Repeat("x", 257) + `"}`},
		{"gemini null contents", "GEMINI", `{"contents":null}`},
		{"gemini null config", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":null}`},
		{"gemini null count", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"candidateCount":null}}`},
		{"gemini fractional count", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"candidateCount":1.5}}`},
		{"gemini duplicate modality", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"responseModalities":["IMAGE","IMAGE"]}}`},
		{"gemini unknown modality", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"responseModalities":["PICTURE"]}}`},
		{"gemini null image config", "GEMINI", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"imageConfig":null}}`},
		{"gemini null signature", "GEMINI", `{"contents":[{"parts":[{"text":"cat","thoughtSignature":null}]}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := Convert(Input{ClientProtocol: test.protocol, ProviderProtocol: test.protocol, PublicModel: "image-demo", UpstreamModel: "model", Request: json.RawMessage(test.request)})
			if out.Compatible || out.Issue == nil || out.Issue.Stage != "decode" || len(out.ImageRequest) != 0 || len(out.ProviderRequest) != 0 {
				t.Fatalf("invalid source JSON reached conversion: %+v", out)
			}
		})
	}
}

func TestPreviewSchemaPreservesOmittedDefaultsAndNativeExtensionFields(t *testing.T) {
	for _, test := range []struct {
		name, protocol, model, request string
		preserved                      []string
		excluded                       []string
	}{
		{"openai model-specific combinations", "OPENAI", "gpt-image-1.5", `{"prompt":"cat","n":2,"size":"1200x800","quality":"hd","background":"transparent","output_format":"png","output_compression":60,"style":"vivid"}`, []string{`"n":2`, `"size":"1200x800"`, `"quality":"hd"`, `"background":"transparent"`, `"output_format":"png"`, `"output_compression":60`, `"style":"vivid"`}, nil},
		{"openai defaults", "OPENAI", "gpt-image-1", `{"prompt":"cat"}`, []string{`"prompt":"cat"`}, nil},
		{"gemini defaults", "GEMINI", "gemini-2.5-flash-image", `{"contents":[{"parts":[{"text":"cat"}]}]}`, []string{`"text":"cat"`}, nil},
		{"gemini native extensions", "GEMINI", "gemini-2.5-flash-image", `{"contents":[{"parts":[{"text":"cat"}]}],"generationConfig":{"temperature":0,"imageConfig":{"aspectRatio":"16:9","imageSize":"2K"},"vendorFlag":true},"vendorRequestFlag":"preserved"}`, []string{`"temperature":0`, `"aspectRatio":"16:9"`, `"imageSize":"2K"`, `"vendorFlag":true`}, []string{`"vendorRequestFlag"`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := Convert(Input{ClientProtocol: test.protocol, ProviderProtocol: test.protocol, PublicModel: "image-demo", UpstreamModel: test.model, Request: json.RawMessage(test.request)})
			if !out.Compatible {
				t.Fatalf("valid request rejected: %+v", out.Issue)
			}
			for _, expected := range test.preserved {
				if !strings.Contains(string(out.ProviderRequest), expected) {
					t.Fatalf("lost %s in %s", expected, out.ProviderRequest)
				}
			}
			for _, unexpected := range test.excluded {
				if strings.Contains(string(out.ProviderRequest), unexpected) {
					t.Fatalf("forwarded unknown root parameter without passthrough: %s in %s", unexpected, out.ProviderRequest)
				}
			}
		})
	}
}
