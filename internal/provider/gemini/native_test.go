package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestNativeResponseFailureKeepsSafeReason(t *testing.T) {
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	executor := newTestExecutor(t, "https://example.test", Config{})
	response := []byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"c2VjcmV0"}}]},"finishReason":"STOP"}]}`)
	result := executor.submitResponseOutcome(httpx.Exchange{Body: response, StatusCode: 200, Stage: provider.ExchangeResponseCompleted}, snapshot)
	if result.Failure == nil || result.Failure.Message != "Gemini response inlineData has a missing or non-image MIME type" || result.Failure.PublicMessage != result.Failure.Message || result.Failure.PublicStatus != 502 {
		t.Fatalf("failure = %+v", result.Failure)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := safeMessage(errors.New("api_key=private-token")); strings.Contains(got, "private-token") {
		t.Fatal("arbitrary error text leaked")
	}
}

func TestNativeStreamAcceptsFinalJSONResponse(t *testing.T) {
	body := `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":"aW1hZ2U="}}]},"finishReason":"STOP"}],"modelVersion":"image-version"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ":streamGenerateContent") {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Stream: true, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	result := newTestExecutor(t, server.URL, Config{}).Submit(context.Background(), snapshot)
	if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
		t.Fatalf("result = %+v", result)
	}
	defer func() { _ = result.Completion.Outputs[0].Inline.Close() }()
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	var chunks []json.RawMessage
	if err := json.Unmarshal(result.Completion.NativeResponse.Body, &chunks); err != nil || len(chunks) != 1 {
		t.Fatalf("final chunks = %d, error = %v", len(chunks), err)
	}
	if !bytes.Contains(chunks[0], []byte(`"modelVersion":"image-version"`)) {
		t.Fatal("native metadata was lost")
	}
}

func TestNativeHTTP200ErrorPreservesUpstreamReason(t *testing.T) {
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Stream: true, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	x := httpx.Exchange{StatusCode: 200, Stage: provider.ExchangeResponseCompleted, Body: []byte(`{"error":{"code":400,"message":"Unsupported resolution"}}`)}
	result := newTestExecutor(t, "https://example.test", Config{}).submitResponseOutcome(x, snapshot)
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if result.Failure == nil || result.Failure.PublicMessage != "Unsupported resolution" || result.Failure.PublicStatus != 502 {
		t.Fatalf("failure = %+v", result.Failure)
	}
}

func TestNativeRequestRestoresArtifactInItsOriginalPart(t *testing.T) {
	t.Parallel()
	snapshot := testSnapshot(media.OperationEdit)
	snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "input-one"}}
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":""},"thoughtSignature":"signature"},{"text":"continue"}]}],"generationConfig":{"imageConfig":{"imageSize":"4K"},"thinkingConfig":{"includeThoughts":true}},"tools":[{"googleSearch":{}}]}`), Images: []media.ProtocolImageBinding{{Pointer: "/contents/0/parts/0/inlineData/data", Index: 0}}}
	executor := newTestExecutor(t, "https://example.test", Config{InputResolver: inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (Input, error) {
		if ref.ArtifactID != "input-one" {
			t.Fatal(ref)
		}
		return Input{MediaType: "image/webp", Reader: io.NopCloser(strings.NewReader("verified bytes"))}, nil
	})})
	body, err := executor.requestBody(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(body)
	for _, expected := range []string{`"data":"dmVyaWZpZWQgYnl0ZXM="`, `"mimeType":"image/webp"`, `"thoughtSignature":"signature"`, `"imageSize":"4K"`, `"thinkingConfig":{"includeThoughts":true}`, `"tools":[{"googleSearch":{}}]`} {
		if !bytes.Contains(encoded, []byte(expected)) {
			t.Fatalf("missing %s in %s", expected, encoded)
		}
	}
	if bytes.Contains(snapshot.Request.NativeRequest.Body, []byte("dmVyaWZpZWQgYnl0ZXM=")) {
		t.Fatal("durable request was mutated")
	}
}

func TestNativeCompletionPreservesCandidateMetadataAndMovesImageBytes(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"candidates":[{"index":2,"content":{"role":"model","parts":[{"text":"Here it is","thoughtSignature":"opaque"},{"inlineData":{"mimeType":"image/jpeg","data":"aW1hZ2U="}}]},"finishReason":"STOP","safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"NEGLIGIBLE"}],"groundingMetadata":{"webSearchQueries":["reference"]}}],"modelVersion":"gemini-image-version","responseId":"upstream-response","usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"totalTokenCount":18,"thoughtsTokenCount":3}}`)
	completion, err := nativeCompletion(raw, 5, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(completion.Outputs) != 1 || completion.Outputs[0].MediaType != "image/jpeg" || completion.ProviderRequestID != "upstream-response" || completion.Usage != (media.Usage{}) || completion.TokenUsage == nil || completion.TokenUsage.InputTokens == nil || *completion.TokenUsage.InputTokens != 11 || completion.TokenUsage.OutputTokens == nil || *completion.TokenUsage.OutputTokens != 7 || completion.TokenUsage.TotalTokens == nil || *completion.TokenUsage.TotalTokens != 18 {
		t.Fatalf("completion=%+v", completion)
	}
	image, _ := io.ReadAll(completion.Outputs[0].Inline)
	_ = completion.Outputs[0].Inline.Close()
	if string(image) != "image" || completion.NativeResponse.Images[0].Pointer != "/candidates/0/content/parts/1/inlineData/data" {
		t.Fatalf("image=%s bindings=%+v", image, completion.NativeResponse.Images)
	}
	var expected any
	_ = json.Unmarshal(raw, &expected)
	_ = nativeSet(expected, completion.NativeResponse.Images[0].Pointer, "")
	encoded, _ := json.Marshal(expected)
	if !bytes.Equal(encoded, completion.NativeResponse.Body) {
		t.Fatalf("metadata changed: %s", completion.NativeResponse.Body)
	}
}

func TestNativeCompletionDoesNotPersistExternalFileURIs(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"candidates":[{"content":{"parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://files.example.test/generated.png"}},{"inlineData":{"mimeType":"image/jpeg","data":"aW1hZ2U="}},{"file_data":{"mime_type":"image/webp","file_uri":"https://files.example.test/other.webp"}}]},"finishReason":"STOP"}]}`)
	completion, err := nativeCompletion(raw, 5, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(completion.Outputs) != 3 || len(completion.NativeResponse.Images) != 3 {
		t.Fatalf("image outputs lost: outputs=%d bindings=%+v", len(completion.Outputs), completion.NativeResponse.Images)
	}
	defer func() { _ = completion.Outputs[1].Inline.Close() }()
	if completion.Outputs[0].Kind != provider.OutputSourceRemoteURL || completion.Outputs[0].URL != "https://files.example.test/generated.png" ||
		completion.Outputs[2].Kind != provider.OutputSourceRemoteURL || completion.Outputs[2].URL != "https://files.example.test/other.webp" ||
		completion.NativeResponse.Images[0].Pointer != "/candidates/0/content/parts/0/inlineData/data" ||
		completion.NativeResponse.Images[1].Pointer != "/candidates/0/content/parts/1/inlineData/data" ||
		completion.NativeResponse.Images[2].Pointer != "/candidates/0/content/parts/2/inline_data/data" {
		t.Fatalf("unexpected image outputs or bindings: outputs=%+v bindings=%+v", completion.Outputs, completion.NativeResponse.Images)
	}
	if err := completion.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded := string(completion.NativeResponse.Body)
	for _, forbidden := range []string{"fileUri", "file_uri", "files.example.test"} {
		if strings.Contains(encoded, forbidden) {
			t.Fatalf("external file URI persisted in native response: %s", encoded)
		}
	}
	for _, expected := range []string{`"mimeType":"image/png"`, `"mime_type":"image/webp"`, `"mimeType":"image/jpeg"`, `"data":""`} {
		if !strings.Contains(encoded, expected) {
			t.Fatalf("non-URL media metadata was lost (%s): %s", expected, encoded)
		}
	}
}

func TestNativeCompletionRejectsInvalidImageFileURL(t *testing.T) {
	raw := []byte(`{"candidates":[{"content":{"parts":[{"fileData":{"mimeType":"image/png","fileUri":"invalid"}}]},"finishReason":"STOP"}]}`)
	if _, err := nativeCompletion(raw, 100, "", false); err == nil {
		t.Fatal("expected invalid image URL to fail")
	}
}

func TestNativeCompletionPreservesAdmittedLargeMetadata(t *testing.T) {
	signature := strings.Repeat("s", 2<<20)
	raw := []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + signature + `","inlineData":{"mimeType":"image/jpeg","data":"aW1hZ2U="}}]},"finishReason":"STOP"}]}`)
	completion, err := nativeCompletion(raw, int64(len(raw)), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = completion.Outputs[0].Inline.Close() }()
	if err := completion.Validate(); err != nil {
		t.Fatal(err)
	}
	count, err := completion.NativeResponse.FinalImageCount(len(completion.Outputs))
	if err != nil || count != 1 {
		t.Fatalf("final images = %d, error = %v", count, err)
	}
	var restored any
	if err := json.Unmarshal(completion.NativeResponse.Body, &restored); err != nil {
		t.Fatal(err)
	}
	if err := nativeSet(restored, completion.NativeResponse.Images[0].Pointer, "aW1hZ2U="); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(restored)
	if err != nil {
		t.Fatal(err)
	}
	var original any
	if err := json.Unmarshal(raw, &original); err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(original)
	if err != nil || !bytes.Equal(encoded, expected) {
		t.Fatal("large completion metadata was changed")
	}
}

func TestNativeLargeMetadataUsesProviderHTTPBudget(t *testing.T) {
	body := `{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + strings.Repeat("s", 2<<20) + `","inlineData":{"mimeType":"image/jpeg","data":"aW1hZ2U="}}]},"finishReason":"STOP"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	for _, test := range []struct {
		name  string
		limit int64
		valid bool
	}{
		{"within budget", int64(len(body)), true},
		{"over budget", int64(len(body) - 1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor := newTestExecutor(t, server.URL, Config{MaxOutputBytes: test.limit})
			outcome := executor.Submit(context.Background(), snapshot)
			if err := outcome.Validate(); err != nil {
				t.Fatal(err)
			}
			if test.valid {
				if outcome.Disposition != provider.SubmissionCompleted {
					t.Fatalf("admitted response rejected: %+v", outcome.Failure)
				}
				for _, output := range outcome.Completion.Outputs {
					_ = output.Inline.Close()
				}
			} else if outcome.Completion != nil || outcome.Failure == nil {
				t.Fatal("provider HTTP response exceeded its budget without failing")
			}
		})
	}
}

func TestNativeCompletionSupportsTextAndSafetyButRejectsIncompleteResponses(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"candidates":[{"content":{"parts":[{"text":"cannot draw this"}]},"finishReason":"SAFETY"}]}`, `{"promptFeedback":{"blockReason":"SAFETY","safetyRatings":[]}}`} {
		completion, err := nativeCompletion([]byte(body), 100, "", false)
		if err != nil || len(completion.Outputs) != 0 || completion.NativeResponse == nil {
			t.Fatalf("body=%s completion=%+v err=%v", body, completion, err)
		}
	}
	for _, test := range []struct {
		body   string
		stream bool
	}{
		{`{}`, false}, {`{"error":{"message":"failed"}}`, false}, {`{"candidates":[]}`, false},
		{`[{"candidates":[{"content":{"parts":[{"text":"unfinished"}]}}]}]`, true},
		{`[{"candidates":[{"finishReason":"STOP"}]},{"error":{"message":"failed"}}]`, true},
		{`[{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"content":{"parts":[{"text":"unfinished"}]}}]}]`, true},
	} {
		if _, err := nativeCompletion([]byte(test.body), 100, "", test.stream); err == nil {
			t.Fatalf("accepted incomplete response %s", test.body)
		}
	}
}

func TestNativeCompletionPreservesThoughtImagesWithoutImageUsage(t *testing.T) {
	for _, test := range []struct {
		name      string
		body      string
		stream    bool
		artifacts int
		finals    int64
	}{
		{"thought and final", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":"dGhvdWdodA=="}},{"thoughtSignature":"signature","inlineData":{"mimeType":"image/png","data":"ZmluYWw="}}]},"finishReason":"STOP"}]}`, false, 2, 1},
		{"thought only", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":"dGhvdWdodA=="}}]},"finishReason":"STOP"}]}`, false, 1, 0},
		{"multiple frames", `[{"candidates":[{"index":0,"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":"dGhvdWdodA=="}}]}}]},{"candidates":[{"index":0,"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":"dGhvdWdodA=="}}]}}]},{"candidates":[{"index":0,"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"ZmluYWw="}}]},"finishReason":"STOP"}]}]`, true, 3, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			completion, err := nativeCompletion([]byte(test.body), 100, "", test.stream)
			if err != nil {
				t.Fatal(err)
			}
			if len(completion.Outputs) != test.artifacts || len(completion.NativeResponse.Images) != test.artifacts {
				t.Fatalf("native media was discarded: %+v", completion)
			}
			if len(completion.UsageMeasurements) != 1 || completion.UsageMeasurements[0].Quantity != test.finals {
				t.Fatalf("thought image was charged: %+v", completion.UsageMeasurements)
			}
			var restored any
			if err := json.Unmarshal(completion.NativeResponse.Body, &restored); err != nil {
				t.Fatal(err)
			}
			for _, binding := range completion.NativeResponse.Images {
				output := completion.Outputs[binding.Index]
				data, err := io.ReadAll(output.Inline)
				_ = output.Inline.Close()
				if err != nil {
					t.Fatal(err)
				}
				if err := nativeSet(restored, binding.Pointer, base64.StdEncoding.EncodeToString(data)); err != nil {
					t.Fatal(err)
				}
			}
			var original any
			_ = json.Unmarshal([]byte(test.body), &original)
			want, _ := json.Marshal(original)
			got, _ := json.Marshal(restored)
			if !bytes.Equal(want, got) {
				t.Fatalf("native response fidelity changed: %s", got)
			}
		})
	}
}

type nativeProgressFunc func(context.Context, provider.ExecutionSnapshot, provider.StreamEvent) error

func (sink nativeProgressFunc) Publish(ctx context.Context, snapshot provider.ExecutionSnapshot, event provider.StreamEvent) error {
	return sink(ctx, snapshot, event)
}

func TestNativeStreamingPublishesTextBeforeUpstreamFinishesAndDefersImages(t *testing.T) {
	t.Parallel()
	published := make(chan provider.StreamEvent, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-2.0-flash-image:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" || r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("request=%s headers=%v", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"working\"}]}}]}\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"aW1hZ2U=\"}}]},\"finishReason\":\"STOP\"}]}\n\n")
	}))
	defer server.Close()
	executor := newTestExecutor(t, server.URL, Config{ProgressSink: nativeProgressFunc(func(_ context.Context, _ provider.ExecutionSnapshot, event provider.StreamEvent) error {
		published <- event
		return nil
	})})
	snapshot := testSnapshot(media.OperationGenerate)
	snapshot.Request.NativeRequest = &media.ProtocolPayload{Protocol: "GEMINI", Stream: true, Body: json.RawMessage(`{"contents":[{"parts":[{"text":"draw"}]}]}`)}
	done := make(chan provider.Submission, 1)
	go func() { done <- executor.Submit(context.Background(), snapshot) }()
	select {
	case event := <-published:
		if !bytes.Contains(event.Data, []byte("working")) {
			t.Error(string(event.Data))
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("text progress waited for upstream completion")
	}
	close(release)
	outcome := <-done
	if outcome.Disposition != provider.SubmissionCompleted || len(outcome.Completion.Outputs) != 1 || !outcome.Completion.NativeResponse.Stream {
		t.Fatalf("outcome=%+v", outcome)
	}
	_ = outcome.Completion.Outputs[0].Inline.Close()
	select {
	case event := <-published:
		t.Fatalf("image escaped durable completion: %s", event.Data)
	default:
	}
}

func TestNativeRequestPreservesPDFAndVideoInlineMediaTypes(t *testing.T) {
	t.Parallel()

	pdfBytes := []byte("%PDF-1.7\n%%EOF")
	mp4Bytes := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}

	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}}]},"finishReason":"STOP"}]}`)
	}))
	defer server.Close()

	executor := newTestExecutor(t, server.URL, Config{
		InputResolver: inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (Input, error) {
			switch ref.ArtifactID {
			case "art_pdf":
				return Input{Reader: io.NopCloser(bytes.NewReader(pdfBytes)), MediaType: "application/pdf", Filename: "doc.pdf", SizeBytes: int64(len(pdfBytes))}, nil
			case "art_video":
				return Input{Reader: io.NopCloser(bytes.NewReader(mp4Bytes)), MediaType: "video/mp4", Filename: "clip.mp4", SizeBytes: int64(len(mp4Bytes))}, nil
			default:
				return Input{}, errors.New("unexpected artifact " + ref.ArtifactID)
			}
		}),
	})

	snapshot := testSnapshot(media.OperationEdit)
	snapshot.UpstreamModelID = "gemini-3.1-flash-image-preview"
	snapshot.Request.Inputs = []media.ArtifactReference{
		{ArtifactID: "art_pdf", MediaType: "application/pdf"},
		{ArtifactID: "art_video", MediaType: "video/mp4"},
	}
	snapshot.Request.NativeRequest = &media.ProtocolPayload{
		Protocol: "GEMINI",
		Body:     json.RawMessage(`{"contents":[{"role":"user","parts":[{"text":"visualize"},{"inlineData":{"mimeType":"application/pdf","data":""}},{"inlineData":{"mimeType":"video/mp4","data":""}}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"]}}`),
		Images: []media.ProtocolImageBinding{
			{Pointer: "/contents/0/parts/1/inlineData/data", Index: 0},
			{Pointer: "/contents/0/parts/2/inlineData/data", Index: 1},
		},
	}

	outcome := executor.Submit(context.Background(), snapshot)
	if outcome.Disposition != provider.SubmissionCompleted {
		t.Fatalf("Submit() = %+v, failure = %+v", outcome, outcome.Failure)
	}
	for _, out := range outcome.Completion.Outputs {
		if out.Inline != nil {
			_ = out.Inline.Close()
		}
	}

	contents, _ := captured["contents"].([]any)
	firstContent, _ := contents[0].(map[string]any)
	parts, _ := firstContent["parts"].([]any)
	if len(parts) != 3 {
		t.Fatalf("upstream parts = %+v", parts)
	}
	pdfPart, _ := parts[1].(map[string]any)["inlineData"].(map[string]any)
	videoPart, _ := parts[2].(map[string]any)["inlineData"].(map[string]any)
	if pdfPart["mimeType"] != "application/pdf" || pdfPart["data"] != base64.StdEncoding.EncodeToString(pdfBytes) {
		t.Fatalf("PDF inlineData corrupted: %+v", pdfPart)
	}
	if videoPart["mimeType"] != "video/mp4" || videoPart["data"] != base64.StdEncoding.EncodeToString(mp4Bytes) {
		t.Fatalf("video inlineData corrupted: %+v", videoPart)
	}
}
