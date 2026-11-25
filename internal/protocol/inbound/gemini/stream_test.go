package geminiin

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

type geminiProgressFunc func(context.Context, string, string, string) ([]provider.ProgressEvent, error)

func (reader geminiProgressFunc) ReadProgress(ctx context.Context, tenant, jobID, cursor string) ([]provider.ProgressEvent, error) {
	return reader(ctx, tenant, jobID, cursor)
}

func TestNativeStreamEmitsLiveTextAndRestoresDurableImageWithoutDuplicate(t *testing.T) {
	t.Parallel()
	textFrame := `{"candidates":[{"content":{"parts":[{"text":"working","thoughtSignature":"opaque"}]},"index":0}]}`
	imageFrame := `{"candidates":[{"index":0,"content":{"parts":[{"inlineData":{"data":"","mimeType":"image/webp"}}]},"finishReason":"STOP"}],"modelVersion":"upstream-model"}`
	completed := completedGeminiJob()
	completed.Result.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Stream: true, Body: json.RawMessage("[" + textFrame + "," + imageFrame + "]"), Images: []media.ProtocolImageBinding{{Pointer: "/1/candidates/0/content/parts/0/inlineData/data", Index: 0}}}
	controller := &geminiRecordingController{job: jobcontrol.Job{Snapshot: completed.Snapshot}, artifacts: []jobcontrol.Artifact{{ID: "output", MediaType: "image/webp", Bytes: []byte("verified")}}}
	controller.job.Snapshot.Status = job.StatusProviderPending
	waitConfig := defaultGeminiWaitConfig()
	waitConfig.Timeout = 5 * time.Second
	waitConfig.Progress = geminiProgressFunc(func(_ context.Context, tenant, jobID, cursor string) ([]provider.ProgressEvent, error) {
		if tenant != "ten_gemini" || jobID != geminiJobID {
			t.Errorf("progress ownership=%s %s", tenant, jobID)
		}
		if cursor != "" {
			return nil, nil
		}
		return []provider.ProgressEvent{{Cursor: "1", Event: provider.StreamEvent{Data: json.RawMessage(textFrame)}}}, nil
	})
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	handler, _ := newGeminiHTTPFixture(t, creator, controller, waitConfig, defaultGeminiHandlerOptions())
	server := httptest.NewServer(handler)
	defer server.Close()
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/v1beta/models/image-pro:streamGenerateContent?alt=sse", strings.NewReader(validGeminiBody("draw")))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", "m2a_live_gemini")
	request.Header.Set("Idempotency-Key", "streaming-key-1")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close test resource: %v", err)
		}
	}()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status=%d headers=%v", response.StatusCode, response.Header)
	}
	reader := bufio.NewReader(response.Body)
	first, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(first, `"text":"working"`) {
		t.Fatalf("live text=%s error=%v", first, err)
	}
	controller.mu.Lock()
	if controller.listCalls != 0 {
		t.Error("image projection occurred before completion")
	}
	controller.job = completed
	controller.mu.Unlock()
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	all := first + string(rest)
	if strings.Count(all, `"text":"working"`) != 1 || !strings.Contains(all, `"data":"dmVyaWZpZWQ="`) || !strings.Contains(all, `"mimeType":"image/webp"`) {
		t.Fatalf("stream=%s", all)
	}
	creator.mu.Lock()
	defer creator.mu.Unlock()
	if creator.command.SubmissionID == "" || !creator.command.CanonicalRequest.NativeRequest.Stream {
		t.Fatalf("command=%+v", creator.command)
	}
}

func TestNativeResponsePreservesTextOnlySafetyAndStreamingReplay(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		body := `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":5},"modelVersion":"image-model"}`
		path := "/v1beta/models/image-pro:generateContent"
		if stream {
			body = "[" + body + "]"
			path = "/v1beta/models/image-pro:streamGenerateContent"
		}
		completed := completedGeminiJob()
		completed.Result.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Stream: stream, Body: json.RawMessage(body)}
		handler, _ := newGeminiHTTPFixture(t, &geminiRecordingCreator{result: geminiAcceptedJob()}, &geminiRecordingController{job: completed}, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(validGeminiBody("draw")))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("x-goog-api-key", "m2a_live_gemini")
		request.Header.Set("Idempotency-Key", "native-replay-1")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 || response.Header().Get("Idempotency-Replayed") != "" || !json.Valid(response.Body.Bytes()) || !strings.Contains(response.Body.String(), `"blockReason":"SAFETY"`) {
			t.Fatalf("response=%d %s", response.Code, response.Body.String())
		}
	}
}

func TestStreamGenerateContentAltJSONRetainsStreamingJobSemantics(t *testing.T) {
	t.Parallel()

	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	completed := completedGeminiJob()
	handler, _ := newGeminiHTTPFixture(t, creator, &geminiRecordingController{job: completed}, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	request := httptest.NewRequest(http.MethodPost, "/v1beta/models/image-pro:streamGenerateContent?alt=json", strings.NewReader(validGeminiBody("draw")))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", "m2a_live_gemini")
	request.Header.Set("Idempotency-Key", "stream-json-1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || !json.Valid(response.Body.Bytes()) {
		t.Fatalf("response=%d content-type=%q body=%s", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
	if !strings.HasPrefix(strings.TrimSpace(response.Body.String()), "[") {
		t.Fatalf("stream alt=json response is not a JSON chunk array: %s", response.Body.String())
	}
	creator.mu.Lock()
	defer creator.mu.Unlock()
	if creator.command.SubmissionID == "" || creator.command.CanonicalRequest.NativeRequest == nil || !creator.command.CanonicalRequest.NativeRequest.Stream {
		t.Fatalf("stream semantics were lost for alt=json: %+v", creator.command)
	}
}

func TestSDKRequestsMayOmitSubmissionIDWithoutAccidentalReplay(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"generateContent", "streamGenerateContent"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			completed := completedGeminiJob()
			body := `{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}]}`
			stream := operation == "streamGenerateContent"
			if stream {
				body = "[" + body + "]"
			}
			completed.Result.NativeResponse = &media.ProtocolPayload{Protocol: "GEMINI", Stream: stream, Body: json.RawMessage(body)}
			creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
			handler, _ := newGeminiHTTPFixture(t, creator, &geminiRecordingController{job: completed}, defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
			var identities []string
			for _, supplied := range []string{"", "", "sdk-explicit-key", "sdk-explicit-key"} {
				request := httptest.NewRequest(http.MethodPost, "/v1beta/models/image-pro:"+operation, strings.NewReader(validGeminiBody("draw")))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("x-goog-api-key", "m2a_live_gemini")
				if supplied != "" {
					request.Header.Set("Idempotency-Key", supplied)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusOK || !json.Valid(response.Body.Bytes()) {
					t.Fatalf("response=%d %s", response.Code, response.Body.String())
				}
				creator.mu.Lock()
				identities = append(identities, creator.command.SubmissionID)
				creator.mu.Unlock()
			}
			if !strings.HasPrefix(identities[0], "gem_") || len(identities[0]) < 30 || !strings.HasPrefix(identities[1], "gem_") || identities[0] == identities[1] {
				t.Fatalf("requests without keys did not receive distinct random identities: %q", identities[:2])
			}
			if identities[2] == identities[3] || !strings.HasPrefix(identities[2], "gem_") || !strings.HasPrefix(identities[3], "gem_") {
				t.Fatalf("explicit client keys were reused: %q", identities[2:])
			}
		})
	}
}

func TestNativeV1AliasUsesTheSameAuthenticatedDurablePipeline(t *testing.T) {
	t.Parallel()
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), defaultGeminiHandlerOptions())
	request := httptest.NewRequest(http.MethodPost, "/v1/models/image-pro:generateContent", strings.NewReader(validGeminiBody("draw")))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", "m2a_live_gemini")
	request.Header.Set("Idempotency-Key", "native-v1-alias")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 200 || creator.calls != 1 || creator.command.SubmissionID == "" || creator.command.CanonicalRequest.NativeRequest.APIVersion != "v1" {
		t.Fatalf("response=%d calls=%d command=%+v", response.Code, creator.calls, creator.command)
	}
}

func TestStreamChunkDigestSurvivesJSONBNumberNormalization(t *testing.T) {
	if streamChunkDigest([]byte(`{"value":-1.2300e-3,"id":9007199254740993}`)) != streamChunkDigest([]byte(`{"id":9007199254740993,"value":-0.00123}`)) {
		t.Fatal("equivalent JSON numbers changed the live stream digest")
	}
	if streamChunkDigest([]byte(`{"id":9007199254740993}`)) == streamChunkDigest([]byte(`{"id":9007199254740992}`)) {
		t.Fatal("distinct large integer metadata collided")
	}
}
