package openaiin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/provider"

	"github.com/yukkcat/media2api/internal/media"
)

func TestJSONEditReferencesPrepareExternalURLsAndMaterializeDataURLs(t *testing.T) {
	manager := &editInputManager{}
	creator := &recordingCreator{result: acceptedJob()}
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
	image := editPNG(t, 2, 2, 20)
	requestBody := map[string]any{"model": "image-pro", "prompt": "combine images", "input_fidelity": "high", "moderation": "low", "images": []map[string]string{{"image_url": "https://images.example.com/reference.png"}, {"file_id": "file-reference"}, {"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(image)}}, "mask": map[string]string{"image_url": "https://images.example.com/mask.png"}}
	body, _ := json.Marshal(requestBody)
	request := httptest.NewRequest(http.MethodPost, editPath, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer m2a_live_openai")
	request.Header.Set("Idempotency-Key", "json-references")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	assertEditStatus(t, response, http.StatusOK)
	command := creator.command.CanonicalRequest
	if command.Operation != media.OperationEdit || len(command.Inputs) != 2 || command.Mask == nil || command.NativeRequest == nil {
		t.Fatalf("canonical request = %+v", command)
	}
	if command.Inputs[0].SourceFormat != "URL" || command.Inputs[1].SourceFormat != "BASE64" || command.Mask.SourceFormat != "URL" {
		t.Fatalf("input provenance = inputs %+v mask %+v", command.Inputs, command.Mask)
	}
	if len(creator.command.InputPreparations) != 2 || creator.command.InputPreparations[0].Role != "INPUT" || creator.command.InputPreparations[0].Position != 0 || creator.command.InputPreparations[0].SourceURL != "https://images.example.com/reference.png" || creator.command.InputPreparations[1].Role != "MASK" || creator.command.InputPreparations[1].Position != 0 || creator.command.InputPreparations[1].SourceURL != "https://images.example.com/mask.png" {
		t.Fatalf("input preparations = %+v", creator.command.InputPreparations)
	}
	if !bytes.Equal(manager.artifactBytes(command.Inputs[1].ArtifactID), image) {
		t.Fatal("inline data did not enter Artifact Ingress")
	}
	nativeBody := string(command.NativeRequest.Body)
	if strings.Contains(nativeBody, "https://images.example.com/reference.png") || strings.Contains(nativeBody, "https://images.example.com/mask.png") || strings.Contains(nativeBody, "base64,") || !strings.Contains(nativeBody, `"artifact_index":0`) || !strings.Contains(nativeBody, `"artifact_index":1`) || !strings.Contains(nativeBody, `"artifact_mask":true`) || !strings.Contains(nativeBody, "file-reference") {
		t.Fatalf("native body = %s", command.NativeRequest.Body)
	}
	if string(command.ProviderOptions["input_fidelity"]) != `"high"` || string(command.ProviderOptions["moderation"]) != `"low"` {
		t.Fatalf("edit options = %+v", command.ProviderOptions)
	}
}

func TestOfficialSDKCanOmitModelAndIdempotencyHeader(t *testing.T) {
	creator := &recordingCreator{result: acceptedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), defaultHandlerOptions())
	first := performImageCreate(t, handler, "m2a_live_openai", "", `{"prompt":"draw an image"}`)
	assertEditStatus(t, first, http.StatusOK)
	firstKey := creator.command.SubmissionID
	if creator.command.CanonicalRequest.PublicModelID != "gpt-image-1.5" || len(firstKey) < 8 {
		t.Fatalf("defaults=%+v", creator.command)
	}
	second := performImageCreate(t, handler, "m2a_live_openai", "", `{"prompt":"draw an image"}`)
	assertEditStatus(t, second, http.StatusOK)
	if creator.command.SubmissionID == firstKey {
		t.Fatal("distinct SDK requests shared an invented idempotency identity")
	}
}

func TestNativeImageStreamingReturnsPartialBeforeVerifiedCompletion(t *testing.T) {
	creator := &recordingCreator{result: acceptedJob()}
	controller := editController()
	config := defaultWaitConfig()
	config.Progress = progressReaderFunc(func(_ context.Context, tenant, jobID, cursor string) ([]provider.ProgressEvent, error) {
		if tenant != validOpenAIClient().TenantID || jobID != openAIJobID {
			t.Errorf("progress ownership tenant=%s job=%s", tenant, jobID)
		}
		if cursor != "" {
			return nil, nil
		}
		return []provider.ProgressEvent{{Cursor: "1", Event: provider.StreamEvent{Event: "image_generation.partial_image", Data: json.RawMessage(`{"type":"image_generation.partial_image","b64_json":"cHJldmlldw==","partial_image_index":0}`)}}}, nil
	})
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, config, defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "live-image-stream", `{"model":"image-pro","prompt":"draw","stream":true,"partial_images":1}`)
	assertEditStatus(t, response, http.StatusOK)
	if response.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type = %s", response.Header().Get("Content-Type"))
	}
	text := response.Body.String()
	partial, complete := strings.Index(text, "image_generation.partial_image"), strings.Index(text, "image_generation.completed")
	if partial < 0 || complete <= partial || !strings.Contains(text, "cmVzdWx0") {
		t.Fatalf("SSE response=%s", text)
	}
	if creator.command.CanonicalRequest.NativeRequest == nil || !creator.command.CanonicalRequest.NativeRequest.Stream {
		t.Fatal("stream request did not survive durable mapping")
	}
	if controller.projection != jobcontrol.ProjectionBase64 || controller.getProtocol != clientProtocolIdentity() {
		t.Fatal("stream bypassed authenticated Job/Artifact projection")
	}
}

type progressReaderFunc func(context.Context, string, string, string) ([]provider.ProgressEvent, error)

func (f progressReaderFunc) ReadProgress(ctx context.Context, tenant, jobID, cursor string) ([]provider.ProgressEvent, error) {
	return f(ctx, tenant, jobID, cursor)
}

func TestMultipartEditSupportsWebPAndFidelity(t *testing.T) {
	webp, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ9Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	manager := &editInputManager{}
	creator := &recordingCreator{result: acceptedJob()}
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
	body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit image"), editField("input_fidelity", "high"), editField("moderation", "low"), editUpload("image", "reference.webp", "image/webp", webp))
	assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "edit-webp")), http.StatusOK)
	if string(creator.command.CanonicalRequest.ProviderOptions["input_fidelity"]) != `"high"` {
		t.Fatal("input fidelity dropped")
	}
}

func TestVariationMapsToDurableVariationWithoutInventedPrompt(t *testing.T) {
	creator := &recordingCreator{result: acceptedJob()}
	options := defaultHandlerOptions()
	options.InputIngress = &editInputManager{}
	handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
	body, contentType := editMultipart(t, editField("model", "image-pro"), editField("size", "512x512"), editUpload("image", "reference.png", "image/png", editPNG(t, 2, 2, 20)))
	request := newEditRequest(body, contentType, "variation-request")
	request.URL.Path = variationPath
	response := serveEdit(handler, request)
	assertEditStatus(t, response, http.StatusOK)
	command := creator.command
	if command.SubmissionID == "" || command.CanonicalRequest.Operation != media.OperationVariation || command.CanonicalRequest.Prompt != "" || len(command.CanonicalRequest.Inputs) != 1 {
		t.Fatalf("variation = %+v", command)
	}
}

func TestRenderImagesPreservesOfficialMetadataAndPerImagePrompts(t *testing.T) {
	job := completedJob()
	job.Result.NativeResponse = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"created":1234,"background":"transparent","output_format":"png","quality":"high","size":"1024x1024","trace":{"sequence":9007199254740993},"usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8,"input_tokens_details":{"image_tokens":1,"text_tokens":2}},"data":[{"revised_prompt":"first","seed":9007199254740993},{"revised_prompt":"second","extension":{"label":"second"}}]}`)}
	controller := editController()
	controller.job = job
	controller.artifacts = append(controller.artifacts, controller.artifacts[0])
	creator := &recordingCreator{result: acceptedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "metadata-job", `{"model":"image-pro","prompt":"draw","n":2}`)
	assertEditStatus(t, response, http.StatusOK)
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["created"] != float64(1234) || body["size"] != "1024x1024" || body["usage"] == nil {
		t.Fatalf("metadata lost: %s", response.Body.String())
	}
	data := body["data"].([]any)
	if data[0].(map[string]any)["revised_prompt"] != "first" || data[1].(map[string]any)["revised_prompt"] != "second" {
		t.Fatal("per-image prompts collapsed")
	}
	for _, expected := range []string{`"trace":{"sequence":9007199254740993}`, `"seed":9007199254740993`, `"extension":{"label":"second"}`} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Fatalf("native extension lost precision or disappeared: %s", response.Body.String())
		}
	}
}

func TestNativeJSONResponseCompletesStreamWithoutInventedProgress(t *testing.T) {
	job := completedJob()
	job.Result.NativeResponse = &media.ProtocolPayload{Protocol: "OPENAI", Body: json.RawMessage(`{"created":1234,"trace":{"sequence":9007199254740993},"data":[{"revised_prompt":"first","seed":9007199254740993}]}`)}
	controller := editController()
	controller.job = job
	creator := &recordingCreator{result: acceptedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "json-stream-fallback", `{"model":"image-pro","prompt":"draw","stream":true}`)
	assertEditStatus(t, response, http.StatusOK)
	text := response.Body.String()
	if strings.Count(text, "data: ") != 1 || strings.Contains(text, "partial_image") || !strings.Contains(text, "event: image_generation.completed") {
		t.Fatalf("unexpected fallback events: %s", text)
	}
	for _, expected := range []string{`"created_at":1234`, `"b64_json":"cmVzdWx0"`, `"trace":{"sequence":9007199254740993}`, `"seed":9007199254740993`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("JSON completion metadata missing %s: %s", expected, text)
		}
	}
}

func TestCrossProtocolImagesDoNotLeakNativeExtensions(t *testing.T) {
	job := completedJob()
	job.Result.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"trace":{"sequence":9007199254740993},"data":[{"seed":9007199254740993}]}`)}
	controller := editController()
	controller.job = job
	creator := &recordingCreator{result: acceptedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "cross-protocol-extensions", `{"model":"image-pro","prompt":"draw"}`)
	assertEditStatus(t, response, http.StatusOK)
	if strings.Contains(response.Body.String(), "trace") || strings.Contains(response.Body.String(), "seed") {
		t.Fatalf("unmapped provider fields leaked across protocols: %s", response.Body.String())
	}
}

func TestNativeStreamRehydratesEachVerifiedImageWithItsOwnMetadata(t *testing.T) {
	job := completedJob()
	job.Result.NativeResponse = &media.ProtocolPayload{Protocol: "OPENAI", Stream: true, Body: json.RawMessage(`[{"type":"image_generation.completed","created_at":100,"size":"1024x1024","usage":{"total_tokens":7},"seed":9007199254740993},{"type":"image_generation.completed","created_at":101,"size":"1536x1024","usage":{"total_tokens":9}}]`)}
	controller := editController()
	controller.job = job
	controller.artifacts = append(controller.artifacts, controller.artifacts[0])
	controller.artifacts[1].Bytes = []byte("second")
	creator := &recordingCreator{result: acceptedJob()}
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
	response := performImageCreate(t, handler, "m2a_live_openai", "multi-stream-metadata", `{"model":"image-pro","prompt":"draw","n":2,"stream":true}`)
	assertEditStatus(t, response, http.StatusOK)
	var events []map[string]any
	for _, line := range strings.Split(response.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if len(events) != 2 || events[0]["created_at"] != float64(100) || events[1]["created_at"] != float64(101) || events[0]["size"] != "1024x1024" || events[1]["size"] != "1536x1024" || events[0]["b64_json"] != "cmVzdWx0" || events[1]["b64_json"] != "c2Vjb25k" {
		t.Fatalf("stream output = %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"seed":9007199254740993`) {
		t.Fatalf("stream extension changed: %s", response.Body.String())
	}
}
