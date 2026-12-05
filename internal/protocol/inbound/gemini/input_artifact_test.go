package geminiin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"
	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestGeminiInlineInputMapsEditAndCreatesFreshScopedArtifacts(t *testing.T) {
	t.Parallel()
	manager := &geminiInputManager{}
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	options := defaultGeminiHandlerOptions()
	options.InputIngress = manager
	handler, client := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), options)
	body := inlineBody(generated.Blob{MimeType: "image/png", Data: []byte("image one")}, generated.Blob{MimeType: "image/jpeg", Data: []byte("image two")})
	var first []media.ArtifactReference
	for attempt := range 2 {
		response := performGenerateContent(t, handler, "m2a_live_gemini", "same-inline-job", body)
		if response.Code != http.StatusOK {
			t.Fatalf("attempt %d status=%d body=%s", attempt, response.Code, response.Body.String())
		}
		command := creator.command
		if command.CanonicalRequest.Operation != media.OperationEdit || command.CanonicalRequest.Prompt != "edit these images" || len(command.CanonicalRequest.Inputs) != 2 {
			t.Fatalf("mapped command = %+v", command)
		}
		if attempt == 0 {
			first = command.CanonicalRequest.Inputs
		} else if first[0] == command.CanonicalRequest.Inputs[0] || first[1] == command.CanonicalRequest.Inputs[1] {
			t.Fatal("fresh request reused image identities")
		}
	}
	if len(manager.sessions) != 4 || !reflect.DeepEqual(manager.client, client) || manager.scope != inlineArtifactScope {
		t.Fatalf("ingress scope/client/session count = %s %+v %d", manager.scope, manager.client, len(manager.sessions))
	}
	changed := inlineBody(generated.Blob{MimeType: "image/png", Data: []byte("different image")})
	response := performGenerateContent(t, handler, "m2a_live_gemini", "same-inline-job", changed)
	if response.Code != http.StatusOK {
		t.Fatalf("fresh request with changed image failed: %d %s", response.Code, response.Body.String())
	}
	if creator.calls != 3 || len(manager.sessions) != 5 {
		t.Fatal("changed image did not create a fresh request")
	}
	if inlineArtifactKey("model-a", "same-key", 0) == inlineArtifactKey("model-b", "same-key", 0) ||
		inlineArtifactKey("model-a", "same-key", 0) == inlineArtifactKey("model-a", "same-key", 1) {
		t.Fatal("model or position was omitted from ingress identity")
	}
}

func TestGeminiInlineInputRejectsInvalidRequestBeforeStorage(t *testing.T) {
	t.Parallel()
	image := generated.Blob{MimeType: "image/png", Data: []byte("image")}
	for _, test := range []struct {
		name         string
		body         string
		status       int
		googleStatus string
	}{
		{"invalid Base64", strings.Replace(inlineBody(image), "aW1hZ2U=", "%%%", 1), 400, "INVALID_ARGUMENT"},
		{"empty image", inlineBody(generated.Blob{MimeType: "image/png", Data: []byte{}}), 400, "INVALID_ARGUMENT"},
		{"unsupported MIME on later image", inlineBody(image, generated.Blob{MimeType: "text/plain", Data: []byte("image")}), 422, "FAILED_PRECONDITION"},
		{"too many images", inlineBody(repeatInline(image, 17)...), 400, "INVALID_ARGUMENT"},
		{"oversize image", inlineBody(generated.Blob{MimeType: "image/png", Data: []byte("123456789")}), 413, "RESOURCE_EXHAUSTED"},
		{"oversize total", inlineBody(image, image, image), 413, "RESOURCE_EXHAUSTED"},
		{"mixed part", `{"contents":[{"parts":[{"text":"edit","inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`, 400, "INVALID_ARGUMENT"},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := &geminiInputManager{}
			creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
			options := defaultGeminiHandlerOptions()
			options.InputIngress, options.MaxInlineArtifactBytes, options.MaxInlineTotalBytes = manager, 8, 12
			handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), options)
			response := performGenerateContent(t, handler, "m2a_live_gemini", "invalid-input-job", test.body)
			assertGeminiError(t, response, test.status, test.googleStatus)
			if creator.calls != 0 || len(manager.sessions) != 0 {
				t.Fatal("invalid request reached Intake or created input storage")
			}
		})
	}
}

func TestGeminiBodyByteCapacityIsBoundedAndReleased(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	manager := &geminiInputManager{beforeUpload: func() { close(entered); <-release }}
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	body := inlineBody(generated.Blob{MimeType: "image/png", Data: []byte("image")})
	options := defaultGeminiHandlerOptions()
	options.InputIngress, options.MaxRequestBodyInFlightBytes = manager, int64(len(body))
	handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), options)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- performGenerateContent(t, handler, "m2a_live_gemini", "capacity-input-job", body) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("input upload did not start")
	}
	for _, chunked := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodPost, "/v1beta/models/image-pro:generateContent", strings.NewReader(body))
		request.Header.Set("x-goog-api-key", "m2a_live_gemini")
		request.Header.Set("Idempotency-Key", "capacity-second-job")
		request.Header.Set("Content-Type", "application/json")
		if chunked {
			request.ContentLength = -1
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		assertGeminiError(t, response, 503, "UNAVAILABLE")
		if response.Header().Get("Retry-After") != "1" {
			t.Fatal("capacity failure omitted Retry-After")
		}
	}
	unblock()
	select {
	case response := <-done:
		if response.Code != 200 {
			t.Fatalf("first status=%d body=%s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not release capacity")
	}
	manager.beforeUpload = nil
	response := performGenerateContent(t, handler, "m2a_live_gemini", "capacity-third-job", body)
	if response.Code != 200 {
		t.Fatalf("capacity not released: %d %s", response.Code, response.Body.String())
	}
}

func TestGeminiIngressFailureDoesNotReachIntake(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{artifactingress.ErrStateConflict, fmt.Errorf("private database failure"), context.Canceled} {
		manager := &geminiInputManager{uploadError: failure}
		creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
		options := defaultGeminiHandlerOptions()
		options.InputIngress = manager
		handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), options)
		response := performGenerateContent(t, handler, "m2a_live_gemini", "failed-ingress-job", inlineBody(generated.Blob{MimeType: "image/png", Data: []byte("image")}))
		if !errors.Is(failure, context.Canceled) {
			assertGeminiError(t, response, 503, "UNAVAILABLE")
		}
		if creator.calls != 0 || strings.Contains(response.Body.String(), "private database") {
			t.Fatal("ingress error leaked or reached Intake")
		}
	}
}

func inlineBody(images ...generated.Blob) string {
	prompt := "edit these images"
	parts := []generated.Part{{Text: &prompt}}
	for _, image := range images {
		parts = append(parts, generated.Part{InlineData: &image})
	}
	modalities := []generated.GenerationConfigResponseModalities{generated.IMAGE}
	body, _ := json.Marshal(generated.GenerateContentJSONRequestBody{Contents: []generated.Content{{Parts: parts}}, GenerationConfig: &generated.GenerationConfig{ResponseModalities: &modalities}})
	return string(body)
}

func repeatInline(image generated.Blob, count int) []generated.Blob {
	images := make([]generated.Blob, count)
	for index := range images {
		images[index] = image
	}
	return images
}

func inlineController() *geminiRecordingController {
	return &geminiRecordingController{job: completedGeminiJob(), artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: []byte("result"), MediaType: "image/png"}}}
}

type geminiInputManager struct {
	sessions     map[string]string
	contents     map[string][]byte
	scope        string
	client       intake.AuthenticatedClient
	beforeUpload func()
	uploadError  error
}

func (manager *geminiInputManager) CreateSession(_ context.Context, client intake.AuthenticatedClient, command artifactingress.CreateCommand) (artifactingress.CreateResult, error) {
	if manager.sessions == nil {
		manager.sessions = map[string]string{}
		manager.contents = map[string][]byte{}
	}
	manager.scope, manager.client = command.IdempotencyScope, client
	key := command.IdempotencyScope + ":" + command.IdempotencyKey
	id, replayed := manager.sessions[key]
	if !replayed {
		id = fmt.Sprintf("input-%d", len(manager.sessions))
		manager.sessions[key] = id
	}
	return artifactingress.CreateResult{Session: artifactingress.Session{ID: id}, Replayed: replayed}, nil
}

func (manager *geminiInputManager) GetSession(context.Context, intake.AuthenticatedClient, string) (artifactingress.Session, error) {
	return artifactingress.Session{}, artifactingress.ErrNotFound
}

func (manager *geminiInputManager) Upload(_ context.Context, _ intake.AuthenticatedClient, command artifactingress.UploadCommand) (artifactingress.Session, error) {
	if manager.beforeUpload != nil {
		manager.beforeUpload()
	}
	if manager.uploadError != nil {
		return artifactingress.Session{}, manager.uploadError
	}
	content, err := io.ReadAll(command.Body)
	if err != nil {
		return artifactingress.Session{}, err
	}
	if prior, exists := manager.contents[command.SessionID]; exists && !bytes.Equal(prior, content) {
		return artifactingress.Session{}, &artifactingress.Fault{Kind: artifactingress.FaultConflict, Message: "changed input bytes"}
	}
	manager.contents[command.SessionID] = content
	return artifactingress.Session{Status: artifactingress.StatusCompleted, ArtifactID: "art_" + command.SessionID}, nil
}

func TestGeminiAcceptsPDFAndVideoMultimodalInputsAndRejectsMismatchedMagicBytes(t *testing.T) {
	t.Parallel()

	pdfBytes := []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF")
	mp4Bytes := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0x00, 0x00, 0x00, 0x00}
	webmBytes := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x9F, 0x42, 0x86, 0x81}

	manager := &geminiInputManager{}
	creator := &geminiRecordingCreator{result: geminiAcceptedJob()}
	options := defaultGeminiHandlerOptions()
	options.InputIngress = manager
	handler, _ := newGeminiHTTPFixture(t, creator, inlineController(), defaultGeminiWaitConfig(), options)

	prompt := "draw an infographic summarizing this PDF and video"
	pdfURI := "https://example.test/docs/report.pdf"
	pdfMIME := "application/pdf"
	ytURI := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	videoMIME := "video/mp4"
	modalities := []generated.GenerationConfigResponseModalities{generated.TEXT, generated.IMAGE}

	reqBody, err := json.Marshal(generated.GenerateContentJSONRequestBody{
		Contents: []generated.Content{{Parts: []generated.Part{
			{Text: &prompt},
			{InlineData: &generated.Blob{MimeType: "application/pdf", Data: pdfBytes}},
			{InlineData: &generated.Blob{MimeType: "video/mp4", Data: mp4Bytes}},
			{InlineData: &generated.Blob{MimeType: "video/webm", Data: webmBytes}},
			{FileData: &generated.FileData{FileUri: pdfURI, MimeType: &pdfMIME}},
			{FileData: &generated.FileData{FileUri: ytURI, MimeType: &videoMIME}},
		}}},
		GenerationConfig: &generated.GenerationConfig{ResponseModalities: &modalities},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := performGenerateContent(t, handler, "m2a_live_gemini", "multimodal-job-1", string(reqBody))
	if resp.Code != http.StatusOK {
		t.Fatalf("multimodal request failed: status=%d body=%s", resp.Code, resp.Body.String())
	}
	cmd := creator.command
	if cmd.CanonicalRequest.Operation != media.OperationEdit || len(cmd.CanonicalRequest.Inputs) != 3 {
		t.Fatalf("canonical multimodal request = %+v", cmd.CanonicalRequest)
	}
	if len(cmd.InputPreparations) != 0 {
		t.Fatalf("non-image fileData must remain native references, got preparations = %+v", cmd.InputPreparations)
	}
	if cmd.CanonicalRequest.NativeRequestCompatibleWith("OPENAI") {
		t.Fatal("PDF/video Gemini request must not claim OpenAI compatibility")
	}
	if !bytes.Contains(cmd.CanonicalRequest.NativeRequest.Body, []byte(pdfURI)) || !bytes.Contains(cmd.CanonicalRequest.NativeRequest.Body, []byte(ytURI)) {
		t.Fatalf("native fileData URIs were dropped: %s", cmd.CanonicalRequest.NativeRequest.Body)
	}

	// Fake PDF (plain text declared as application/pdf) must fail with 422 before Intake.
	badResp := performGenerateContent(t, handler, "m2a_live_gemini", "multimodal-bad-pdf", inlineBody(generated.Blob{MimeType: "application/pdf", Data: []byte("not a real pdf")}))
	assertGeminiError(t, badResp, http.StatusUnprocessableEntity, "FAILED_PRECONDITION")
}
