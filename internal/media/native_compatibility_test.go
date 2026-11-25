package media

import (
	"encoding/json"
	"testing"
)

func TestSimpleGeminiRequestCanUseOpenAIWithoutDiscardingNativeFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		body   string
		count  int
		ratio  string
		inputs int
	}{
		{name: "plain prompt", body: `{"contents":[{"parts":[{"text":"  draw a lighthouse  "}]}]}`, count: 1},
		{name: "explicit generation", body: `{"contents":[{"role":"user","parts":[{"text":"  draw a lighthouse  "}]}],"generationConfig":{"candidateCount":2,"responseModalities":["TEXT","IMAGE"],"imageConfig":{"aspectRatio":"1:1"}}}`, count: 2, ratio: "1:1"},
		{name: "ordered inline images", body: `{"contents":[{"parts":[{"text":"  draw a lighthouse  "},{"inlineData":{"mimeType":"image/png","data":""}},{"inlineData":{"mimeType":"image/jpeg","data":""}}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`, count: 1, inputs: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := Request{Kind: KindImage, Operation: OperationGenerate, Prompt: "  draw a lighthouse  ", Output: OutputOptions{Count: test.count, AspectRatio: test.ratio}, NativeRequest: &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(test.body)}}
			if test.inputs != 0 {
				request.Operation = OperationEdit
				request.Inputs = []ArtifactReference{{ArtifactID: "first"}, {ArtifactID: "second"}}
				request.NativeRequest.Images = []ProtocolImageBinding{{Pointer: "/contents/0/parts/1/inlineData/data", Index: 0}, {Pointer: "/contents/0/parts/2/inlineData/data", Index: 1}}
			}
			if !request.NativeRequestCompatibleWith("OPENAI") {
				t.Fatal("losslessly represented request was rejected")
			}
			if string(request.NativeRequest.Body) != test.body || request.NativeRequest.Protocol != "GEMINI" {
				t.Fatal("checking a route mutated the durable native envelope")
			}
		})
	}
}

func TestAdvancedOrDivergentGeminiRequestsStayOnGemini(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		body   string
		change func(*Request)
	}{
		{name: "streaming", change: func(request *Request) { request.NativeRequest.Stream = true }},
		{name: "system instruction", body: `{"contents":[{"parts":[{"text":"draw"}]}],"systemInstruction":{"parts":[{"text":"be precise"}]}}`},
		{name: "tools", body: `{"contents":[{"parts":[{"text":"draw"}]}],"tools":[{"googleSearch":{}}]}`},
		{name: "unknown field", body: `{"contents":[{"parts":[{"text":"draw"}]}],"futureFeature":true}`},
		{name: "model role", body: `{"contents":[{"role":"model","parts":[{"text":"draw"}]}]}`},
		{name: "history", body: `{"contents":[{"parts":[{"text":"draw"}]},{"role":"model","parts":[{"text":"thinking"}]}]}`},
		{name: "signature", body: `{"contents":[{"parts":[{"text":"draw","thoughtSignature":"opaque"}]}]}`},
		{name: "multiple text parts", body: `{"contents":[{"parts":[{"text":"draw"},{"text":"more"}]}]}`},
		{name: "text only output", body: `{"contents":[{"parts":[{"text":"draw"}]}],"generationConfig":{"responseModalities":["TEXT"]}}`},
		{name: "duplicate modalities", body: `{"contents":[{"parts":[{"text":"draw"}]}],"generationConfig":{"responseModalities":["IMAGE","IMAGE"]}}`},
		{name: "temperature", body: `{"contents":[{"parts":[{"text":"draw"}]}],"generationConfig":{"temperature":0.5}}`},
		{name: "image size", body: `{"contents":[{"parts":[{"text":"draw"}]}],"generationConfig":{"imageConfig":{"imageSize":"2K"}}}`},
		{name: "file reference", body: `{"contents":[{"parts":[{"text":"draw"},{"fileData":{"mimeType":"image/png","fileUri":"https://generativelanguage.googleapis.com/v1beta/files/example"}}]}]}`},
		{name: "prompt mismatch", change: func(request *Request) { request.Prompt = " draw " }},
		{name: "count mismatch", change: func(request *Request) { request.Output.Count = 2 }},
		{name: "aspect ratio mismatch", change: func(request *Request) { request.Output.AspectRatio = "16:9" }},
		{name: "unbound canonical input", change: func(request *Request) { request.Inputs = []ArtifactReference{{ArtifactID: "extra"}} }},
		{name: "operation mismatch", change: func(request *Request) { request.Operation = OperationEdit }},
		{name: "canonical provider options", change: func(request *Request) {
			request.ProviderOptions = map[string]json.RawMessage{"extra": json.RawMessage(`true`)}
		}},
		{name: "canonical quality", change: func(request *Request) { request.Output.Quality = "high" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.body
			if body == "" {
				body = `{"contents":[{"parts":[{"text":"draw"}]}]}`
			}
			request := Request{Kind: KindImage, Operation: OperationGenerate, Prompt: "draw", Output: OutputOptions{Count: 1}, NativeRequest: &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(body)}}
			if test.change != nil {
				test.change(&request)
			}
			if request.NativeRequestCompatibleWith("OPENAI") {
				t.Fatal("cross-protocol route would discard or change supplied semantics")
			}
			if !request.NativeRequestCompatibleWith("GEMINI") {
				t.Fatal("same-protocol route was rejected")
			}
		})
	}
}

func TestGeminiImageOrderAndBindingsMustMatchCanonicalInputs(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		change func(*Request)
	}{
		{name: "binding order changed", change: func(request *Request) {
			request.NativeRequest.Images[0].Index, request.NativeRequest.Images[1].Index = 1, 0
		}},
		{name: "binding duplicated", change: func(request *Request) { request.NativeRequest.Images[1] = request.NativeRequest.Images[0] }},
		{name: "binding missing", change: func(request *Request) { request.NativeRequest.Images = request.NativeRequest.Images[:1] }},
		{name: "text after image", change: func(request *Request) {
			request.NativeRequest.Body = json.RawMessage(`{"contents":[{"parts":[{"inlineData":{"mimeType":"image/png","data":""}},{"text":"draw"},{"inlineData":{"mimeType":"image/png","data":""}}]}]}`)
			request.NativeRequest.Images[0].Pointer = "/contents/0/parts/0/inlineData/data"
		}},
		{name: "image metadata", change: func(request *Request) {
			request.NativeRequest.Body = json.RawMessage(`{"contents":[{"parts":[{"text":"draw"},{"inlineData":{"mimeType":"image/png","data":"","displayName":"first"}},{"inlineData":{"mimeType":"image/png","data":""}}]}]}`)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := Request{Kind: KindImage, Operation: OperationEdit, Prompt: "draw", Output: OutputOptions{Count: 1}, Inputs: []ArtifactReference{{ArtifactID: "first"}, {ArtifactID: "second"}}, NativeRequest: &ProtocolPayload{
				Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"},{"inlineData":{"mimeType":"image/png","data":""}},{"inlineData":{"mimeType":"image/png","data":""}}]}]}`),
				Images: []ProtocolImageBinding{{Pointer: "/contents/0/parts/1/inlineData/data", Index: 0}, {Pointer: "/contents/0/parts/2/inlineData/data", Index: 1}},
			}}
			test.change(&request)
			if request.NativeRequestCompatibleWith("OPENAI") {
				t.Fatal("cross-protocol route lost image order or metadata")
			}
		})
	}
}
