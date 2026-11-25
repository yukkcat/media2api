package openaiin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestEditImageHTTPMapsMultipartAndPreservesInputOrder(t *testing.T) {
	t.Parallel()
	first, second := editPNG(t, 2, 2, 20), editPNG(t, 2, 2, 40)
	mask := editPNG(t, 2, 2, 0)
	manager := &editInputManager{}
	creator := &recordingCreator{result: acceptedJob()}
	controller := editController()
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, client := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), options)
	// Files intentionally precede model/prompt; filenames are never media identity.
	body, contentType := editMultipart(t,
		editUpload("image[]", "first.dat", "application/octet-stream", first),
		editField("prompt", "combine the references"),
		editUpload("mask", "mask.dat", "", mask),
		editUpload("image[]", "second.png", "image/png", second),
		editField("model", "image-pro"), editField("n", "2"),
		editField("size", "1536x1024"), editField("quality", "high"),
		editField("background", "transparent"), editField("output_format", "png"),
		editField("output_compression", "75"), editField("user", "operator-client"),
		editField("channel_hint", "9007199254740993"),
	)
	response := serveEdit(handler, newEditRequest(body, contentType, "multipart-order-job"))
	assertEditStatus(t, response, http.StatusOK)
	creator.mu.Lock()
	command, seenClient, calls := creator.command, creator.client, creator.calls
	creator.mu.Unlock()
	if calls != 1 || !reflect.DeepEqual(seenClient, client) || command.SubmissionID == "" || command.ClientProtocol != clientProtocolIdentity() {
		t.Fatalf("unexpected Intake identity: calls=%d client=%+v command=%+v", calls, seenClient, command)
	}
	request := command.CanonicalRequest
	if request.Operation != media.OperationEdit || request.PublicModelID != "image-pro" || request.Prompt != "combine the references" || len(request.Inputs) != 2 || request.Mask == nil {
		t.Fatalf("unexpected edit mapping: %+v", request)
	}
	if request.Output.Count != 2 || request.Output.Width != 1536 || request.Output.Height != 1024 || request.Output.AspectRatio != "3:2" || request.Output.Quality != "high" {
		t.Fatalf("unexpected output options: %+v", request.Output)
	}
	if string(request.ProviderOptions["background"]) != `"transparent"` || string(request.ProviderOptions["output_compression"]) != "75" {
		t.Fatalf("provider options = %v", request.ProviderOptions)
	}
	if request.ExtraParameters == nil || request.ExtraParameters.Protocol != clientProtocol || len(request.ExtraParameters.Fields) != 1 || string(request.ExtraParameters.Fields["channel_hint"]) != `"9007199254740993"` {
		t.Fatalf("multipart scalar must retain its string type: %+v", request.ExtraParameters)
	}
	for index, want := range [][]byte{first, second} {
		if request.Inputs[index].SourceFormat != "BASE64" {
			t.Fatalf("input %d lost its inline source format", index)
		}
		if got := manager.artifactBytes(request.Inputs[index].ArtifactID); !bytes.Equal(got, want) {
			t.Fatalf("input %d bytes were reordered", index)
		}
	}
	if !bytes.Equal(manager.artifactBytes(request.Mask.ArtifactID), mask) {
		t.Fatal("mask was not materialized separately")
	}
	manager.mu.Lock()
	for _, call := range manager.commands {
		if call.MediaType != "image/png" || call.Encoding != artifactingress.EncodingRaw || call.MediaKind != media.KindImage {
			t.Errorf("Ingress command = %+v", call)
		}
	}
	manager.mu.Unlock()
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.getProtocol != clientProtocolIdentity() || controller.listProtocol != clientProtocolIdentity() || controller.projection != jobcontrol.ProjectionBase64 {
		t.Fatal("edit bypassed native Job/Artifact scope")
	}
}

func TestEditImageHTTPRepeatedRequestsCreateFreshInputs(t *testing.T) {
	t.Parallel()
	imageBytes, mask := editPNG(t, 2, 2, 20), editPNG(t, 2, 2, 0)
	manager := &editInputManager{}
	creator := &recordingCreator{result: acceptedJob()}
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
	makeBody := func(filename, contentType string, input, maskBytes []byte) ([]byte, string) {
		return editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"),
			editUpload("image", filename, contentType, input), editUpload("mask", "mask.png", "image/png", maskBytes))
	}
	body, contentType := makeBody("first.bin", "application/octet-stream", imageBytes, mask)
	assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "multipart-replay-job")), http.StatusOK)
	creator.mu.Lock()
	before := creator.command.CanonicalRequest
	creator.result = acceptedJob()
	creator.mu.Unlock()
	body, contentType = makeBody("renamed.png", "image/png", imageBytes, mask)
	response := serveEdit(handler, newEditRequest(body, contentType, "multipart-replay-job"))
	assertEditStatus(t, response, http.StatusOK)
	if response.Header().Get("Idempotency-Replayed") != "" || response.Header().Get("X-Media2API-Job-ID") != openAIJobID {
		t.Fatalf("unexpected replay headers: %v", response.Header())
	}
	creator.mu.Lock()
	after := creator.command.CanonicalRequest
	creator.mu.Unlock()
	if reflect.DeepEqual(before, after) || manager.sessionCount() != 4 {
		t.Fatal("repeated request reused canonical input identities")
	}
	changed := editPNG(t, 2, 2, 80)
	for _, replacement := range []struct{ image, mask []byte }{{changed, mask}, {imageBytes, changed}} {
		body, contentType = makeBody("image.png", "image/png", replacement.image, replacement.mask)
		assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "multipart-replay-job")), http.StatusOK)
	}
	creator.mu.Lock()
	defer creator.mu.Unlock()
	if creator.calls != 4 {
		t.Fatalf("fresh image/mask requests reached Intake %d times, want 4", creator.calls)
	}
}

func TestEditImageHTTPRejectsInvalidMultipartBeforeIngress(t *testing.T) {
	t.Parallel()
	input := editPNG(t, 2, 2, 20)
	valid := func() []editPart {
		return []editPart{editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", input)}
	}
	tooMany := []editPart{editField("model", "image-pro"), editField("prompt", "edit this")}
	for range 17 {
		tooMany = append(tooMany, editUpload("image[]", "image.png", "image/png", input))
	}
	wrongDimensions := editPNG(t, 3, 2, 0)
	transferEncoded := editUpload("image", "image.png", "image/png", input)
	transferEncoded.headers = textproto.MIMEHeader{"Content-Transfer-Encoding": {"quoted-printable"}}
	duplicateContentType := editUpload("image", "image.png", "image/png", input)
	duplicateContentType.headers = textproto.MIMEHeader{"Content-Type": {"image/png", "image/jpeg"}}
	duplicateDisposition := editUpload("image", "image.png", "image/png", input)
	duplicateDisposition.headers = textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="one.png"`, `form-data; name="image"; filename="two.png"`}}
	for _, test := range []struct {
		name     string
		parts    []editPart
		status   int
		truncate bool
	}{
		{"unknown_file", append(valid(), editUpload("invented_field", "extra.png", "image/png", input)), 400, false},
		{"duplicate_prompt", append(valid(), editField("prompt", "different")), 400, false},
		{"duplicate_model", append(valid(), editField("model", "other")), 400, false},
		{"duplicate_n", append(valid(), editField("n", "1"), editField("n", "2")), 400, false},
		{"missing_prompt", []editPart{valid()[0], valid()[2]}, 400, false},
		{"missing_image", valid()[:2], 400, false},
		{"empty_prompt", []editPart{valid()[0], editField("prompt", ""), valid()[2]}, 400, false},
		{"invalid_utf8", []editPart{valid()[0], editField("prompt", string([]byte{0xff})), valid()[2]}, 400, false},
		{"negative_n", append(valid(), editField("n", "-1")), 400, false},
		{"fractional_n", append(valid(), editField("n", "1.0")), 400, false},
		{"n_overflow", append(valid(), editField("n", "99999999999999999")), 400, false},
		{"n_outside_contract", append(valid(), editField("n", "101")), 400, false},
		{"compression_outside_contract", append(valid(), editField("output_compression", "101")), 400, false},
		{"invalid_quality", append(valid(), editField("quality", "ultra")), 400, false},
		{"invalid_size", append(valid(), editField("size", "1024x0")), 400, false},
		{"scalar_as_file", []editPart{editUpload("model", "model.txt", "text/plain", []byte("image-pro")), valid()[1], valid()[2]}, 400, false},
		{"image_as_scalar", []editPart{valid()[0], valid()[1], editField("image", "url")}, 400, false},
		{"empty_image", []editPart{valid()[0], valid()[1], editUpload("image", "image.png", "image/png", nil)}, 400, false},
		{"mixed_image_forms", append(valid(), editUpload("image[]", "another.png", "image/png", input)), 400, false},
		{"repeated_singular_image", append(valid(), valid()[2]), 400, false},
		{"too_many_images", tooMany, 400, false},
		{"duplicate_mask", append(valid(), editUpload("mask", "mask.png", "image/png", input), editUpload("mask", "other.png", "image/png", input)), 400, false},
		{"unsupported_mime_later", append(valid(), editUpload("mask", "mask.jpg", "image/jpeg", input)), 422, false},
		{"invalid_mime", []editPart{valid()[0], valid()[1], editUpload("image", "image.png", "not a MIME type", input)}, 400, false},
		{"wrong_mask_dimensions", append(valid(), editUpload("mask", "mask.png", "image/png", wrongDimensions)), 422, false},
		{"transfer_encoding", []editPart{valid()[0], valid()[1], transferEncoded}, 400, false},
		{"duplicate_content_type", []editPart{valid()[0], valid()[1], duplicateContentType}, 400, false},
		{"duplicate_disposition", []editPart{valid()[0], valid()[1], duplicateDisposition}, 400, false},
		{"truncated_boundary", valid(), 400, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := &editInputManager{}
			creator := &recordingCreator{result: acceptedJob()}
			options := defaultHandlerOptions()
			options.InputIngress = manager
			handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
			body, contentType := editMultipart(t, test.parts...)
			if test.truncate {
				body = body[:len(body)-12]
			}
			assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "invalid-edit-job")), test.status)
			assertEditNoIntakeOrIngress(t, creator, manager)
		})
	}
}

func TestEditImageHTTPReportsInvalidSchemaField(t *testing.T) {
	t.Parallel()
	manager := &editInputManager{}
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, _ := newOpenAIHTTPFixture(t, &recordingCreator{result: acceptedJob()}, editController(), defaultWaitConfig(), options)
	body, contentType := editMultipart(t,
		editField("model", "image-pro"), editField("prompt", "edit this"), editField("quality", "ultra"),
		editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)),
	)
	response := serveEdit(handler, newEditRequest(body, contentType, "edit-invalid-quality"))
	assertEditStatus(t, response, http.StatusBadRequest)
	var result generated.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, response.Body.String())
	}
	if result.Error.Code != "invalid_edit_request" || result.Error.Param == nil || *result.Error.Param != "quality" {
		t.Fatalf("error = %+v, want an invalid quality field diagnostic", result.Error)
	}
	if manager.sessionCount() != 0 {
		t.Fatal("invalid edit schema was accepted into input storage")
	}
}

func TestEditImageHTTPRejectsRequestHeadersBeforeIngress(t *testing.T) {
	t.Parallel()
	body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)))
	for _, test := range []struct {
		name   string
		change func(*http.Request)
		status int
	}{
		{"missing_auth", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"invalid_auth", func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }, 401},
		{"short_idempotency", func(r *http.Request) { r.Header.Set("Idempotency-Key", "short") }, 200},
		{"invalid_idempotency", func(r *http.Request) { r.Header.Set("Idempotency-Key", "invalid key !") }, 200},
		{"duplicate_idempotency", func(r *http.Request) { r.Header.Add("Idempotency-Key", "second-edit-job") }, 200},
		{"wrong_content_type", func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }, 400},
		{"multipart_mixed", func(r *http.Request) {
			r.Header.Set("Content-Type", strings.Replace(contentType, "multipart/form-data", "multipart/mixed", 1))
		}, 400},
		{"duplicate_content_type", func(r *http.Request) { r.Header.Add("Content-Type", contentType) }, 400},
		{"oversize_declared_body", func(r *http.Request) { r.ContentLength = 173 << 20 }, 413},
		{"missing_boundary", func(r *http.Request) { r.Header.Set("Content-Type", "multipart/form-data") }, 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := &editInputManager{}
			creator := &recordingCreator{result: acceptedJob()}
			options := defaultHandlerOptions()
			options.InputIngress = manager
			handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
			request := newEditRequest(body, contentType, "headers-edit-job")
			test.change(request)
			assertEditStatus(t, serveEdit(handler, request), test.status)
			if test.name == "short_idempotency" || test.name == "invalid_idempotency" || test.name == "duplicate_idempotency" {
				if creator.calls != 1 || manager.sessionCount() != 1 {
					t.Fatalf("client idempotency key blocked request: calls=%d sessions=%d", creator.calls, manager.sessionCount())
				}
			} else {
				assertEditNoIntakeOrIngress(t, creator, manager)
			}
		})
	}
}

func TestEditImageHTTPBoundsIndividualTotalAndRequestBytes(t *testing.T) {
	t.Parallel()
	input := editPNG(t, 2, 2, 20)
	parts := []editPart{editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", input)}
	for _, test := range []struct {
		name      string
		parts     []editPart
		configure func(*HandlerOptions, int)
	}{
		{"individual", parts, func(o *HandlerOptions, _ int) { o.MaxEditArtifactBytes = int64(len(input) - 1) }},
		{"total_includes_mask", append(append([]editPart(nil), parts...), editUpload("mask", "mask.png", "image/png", input)), func(o *HandlerOptions, _ int) {
			o.MaxEditArtifactBytes = int64(len(input))
			o.MaxEditTotalBytes = int64(len(input)*2 - 1)
		}},
		{"request", parts, func(o *HandlerOptions, bodySize int) { o.MaxEditRequestBodyBytes = int64(bodySize - 12) }},
		{"scalar", []editPart{parts[0], editField("prompt", strings.Repeat("x", 128<<10+1)), parts[2]}, func(_ *HandlerOptions, _ int) {}},
	} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/chunked_%t", test.name, chunked), func(t *testing.T) {
				manager := &editInputManager{}
				creator := &recordingCreator{result: acceptedJob()}
				options := defaultHandlerOptions()
				options.InputIngress = manager
				body, contentType := editMultipart(t, test.parts...)
				test.configure(&options, len(body))
				handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
				request := newEditRequest(body, contentType, "limit-edit-job")
				if chunked {
					request.ContentLength = -1
				}
				assertEditStatus(t, serveEdit(handler, request), http.StatusRequestEntityTooLarge)
				assertEditNoIntakeOrIngress(t, creator, manager)
			})
		}
	}
}

func TestEditImageHTTPBodyCapacityIsBoundedAndReleased(t *testing.T) {
	t.Parallel()
	for _, firstChunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("first_chunked_%t", firstChunked), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var enterOnce, releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			manager := &editInputManager{beforeUpload: func(ctx context.Context) error {
				enterOnce.Do(func() { close(entered) })
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}
			creator := &recordingCreator{result: acceptedJob()}
			body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)))
			options := defaultHandlerOptions()
			options.InputIngress, options.MaxEditBodyInFlightBytes = manager, int64(len(body))
			handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
			first := newEditRequest(body, contentType, "capacity-first-job")
			if firstChunked {
				first.ContentLength = -1
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- serveEdit(handler, first) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("first upload did not start")
			}
			for _, chunked := range []bool{false, true} {
				request := newEditRequest(body, contentType, "capacity-second-job")
				if chunked {
					request.ContentLength = -1
				}
				response := serveEdit(handler, request)
				assertOpenAIError(t, response, http.StatusServiceUnavailable, "upload_capacity_exhausted")
				if response.Header().Get("Retry-After") != "1" {
					t.Fatal("capacity response omitted retry guidance")
				}
			}
			unblock()
			select {
			case response := <-done:
				assertEditStatus(t, response, http.StatusOK)
			case <-time.After(5 * time.Second):
				t.Fatal("first request did not finish")
			}
			assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "capacity-third-job")), http.StatusOK)
		})
	}
}

func TestEditImageHTTPIngressFailuresDoNotReachIntake(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		failure error
	}{
		{"state_conflict", artifactingress.ErrStateConflict},
		{"private_failure", errors.New("private database password=do-not-leak")},
		{"unavailable", &artifactingress.Fault{Kind: artifactingress.FaultUnavailable, Message: "private object-store failure"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := &editInputManager{uploadError: test.failure}
			creator := &recordingCreator{result: acceptedJob()}
			options := defaultHandlerOptions()
			options.InputIngress = manager
			handler, _ := newOpenAIHTTPFixture(t, creator, editController(), defaultWaitConfig(), options)
			body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)))
			response := serveEdit(handler, newEditRequest(body, contentType, "failed-edit-job"))
			assertEditStatus(t, response, http.StatusServiceUnavailable)
			if strings.Contains(response.Body.String(), "private") || strings.Contains(response.Body.String(), "do-not-leak") {
				t.Fatal("private Ingress failure leaked")
			}
			creator.mu.Lock()
			calls := creator.calls
			creator.mu.Unlock()
			if calls != 0 {
				t.Fatal("Ingress failure reached Intake")
			}
		})
	}
}

func TestEditImageHTTPCanceledUploadCanRetryWithoutCancelingJob(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	manager := &editInputManager{beforeUpload: func(ctx context.Context) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	creator := &recordingCreator{result: acceptedJob()}
	controller := editController()
	options := defaultHandlerOptions()
	options.InputIngress = manager
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), options)
	body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := newEditRequest(body, contentType, "canceled-edit-job").WithContext(ctx)
	done := make(chan struct{})
	go func() { _ = serveEdit(handler, request); close(done) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not stop upload")
	}
	creator.mu.Lock()
	calls := creator.calls
	creator.mu.Unlock()
	if calls != 0 {
		t.Fatal("canceled upload accepted a Job")
	}
	close(release)
	assertEditStatus(t, serveEdit(handler, newEditRequest(body, contentType, "canceled-edit-job")), http.StatusOK)
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.cancelCalls != 0 {
		t.Fatal("upload cancellation called Job cancellation")
	}
}

func TestEditImageHTTPTimeoutKeepsInputsForNativeReplay(t *testing.T) {
	t.Parallel()
	manager := &editInputManager{}
	creator := &recordingCreator{result: acceptedJob()}
	controller := editController()
	controller.job = jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: openAIJobID, Status: job.StatusRunning}}
	options := defaultHandlerOptions()
	options.InputIngress = manager
	waitConfig := defaultWaitConfig()
	waitConfig.Timeout = 20 * time.Millisecond
	handler, _ := newOpenAIHTTPFixture(t, creator, controller, waitConfig, options)
	body, contentType := editMultipart(t, editField("model", "image-pro"), editField("prompt", "edit this"), editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)))
	response := serveEdit(handler, newEditRequest(body, contentType, "timeout-edit-job"))
	assertOpenAIError(t, response, http.StatusGatewayTimeout, "sync_wait_timeout")
	if response.Header().Get("X-Media2API-Job-ID") != openAIJobID {
		t.Fatal("timeout omitted durable Job identity")
	}
	creator.mu.Lock()
	before := creator.command.CanonicalRequest
	creator.result = acceptedJob()
	creator.mu.Unlock()
	controller.mu.Lock()
	controller.job = completedJob()
	controller.mu.Unlock()
	response = serveEdit(handler, newEditRequest(body, contentType, "timeout-edit-job"))
	assertEditStatus(t, response, http.StatusOK)
	creator.mu.Lock()
	after := creator.command.CanonicalRequest
	creator.mu.Unlock()
	if reflect.DeepEqual(before, after) || manager.sessionCount() != 2 {
		t.Fatal("repeated request reused input identity")
	}
	if response.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal("fresh request exposed replay response")
	}
	controller.mu.Lock()
	defer controller.mu.Unlock()
	if controller.cancelCalls != 0 {
		t.Fatal("native timeout canceled the durable Job")
	}
}

type editPart struct {
	name, filename, contentType string
	data                        []byte
	headers                     textproto.MIMEHeader
}

func editField(name, value string) editPart { return editPart{name: name, data: []byte(value)} }
func editUpload(name, filename, contentType string, data []byte) editPart {
	return editPart{name: name, filename: filename, contentType: contentType, data: data}
}

func editMultipart(t *testing.T, parts ...editPart) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, part := range parts {
		header := textproto.MIMEHeader{}
		disposition := fmt.Sprintf(`form-data; name=%q`, part.name)
		if part.filename != "" {
			disposition += fmt.Sprintf(`; filename=%q`, part.filename)
		}
		header.Set("Content-Disposition", disposition)
		if part.contentType != "" {
			header.Set("Content-Type", part.contentType)
		}
		for key, values := range part.headers {
			header[key] = values
		}
		destination, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := destination.Write(part.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func editPNG(t *testing.T, width, height int, red uint8) []byte {
	t.Helper()
	imageData := image.NewNRGBA(image.Rect(0, 0, width, height))
	imageData.SetNRGBA(0, 0, color.NRGBA{R: red, A: 255})
	var data bytes.Buffer
	if err := png.Encode(&data, imageData); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func newEditRequest(body []byte, contentType, key string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer m2a_live_openai")
	request.Header.Set("Idempotency-Key", key)
	request.Header.Set("Content-Type", contentType)
	return request
}

func serveEdit(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func editController() *recordingController {
	return &recordingController{job: completedJob(), artifacts: []jobcontrol.Artifact{{ID: "art_output", Bytes: []byte("result"), MediaType: "image/png"}}}
}

func assertEditStatus(t *testing.T, response *httptest.ResponseRecorder, status int) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status=%d want=%d body=%s", response.Code, status, response.Body.String())
	}
	if status >= 400 {
		var body generated.ErrorResponse
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error.Code == "" || body.Error.Message == "" {
			t.Fatalf("invalid OpenAI error: %s", response.Body.String())
		}
	}
}

func assertEditNoIntakeOrIngress(t *testing.T, creator *recordingCreator, manager *editInputManager) {
	t.Helper()
	creator.mu.Lock()
	calls := creator.calls
	creator.mu.Unlock()
	if calls != 0 || manager.sessionCount() != 0 {
		t.Fatalf("invalid request reached Intake (%d) or Ingress (%d)", calls, manager.sessionCount())
	}
}

type editInputManager struct {
	mu           sync.Mutex
	sessions     map[string]string
	contents     map[string][]byte
	commands     []artifactingress.CreateCommand
	beforeUpload func(context.Context) error
	uploadError  error
}

func (manager *editInputManager) CreateSession(_ context.Context, client intake.AuthenticatedClient, command artifactingress.CreateCommand) (artifactingress.CreateResult, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.sessions == nil {
		manager.sessions = map[string]string{}
		manager.contents = map[string][]byte{}
	}
	key := client.TenantID + ":" + client.ClientKeyID + ":" + command.IdempotencyScope + ":" + command.IdempotencyKey
	id, replayed := manager.sessions[key]
	if !replayed {
		id = fmt.Sprintf("input-%d", len(manager.sessions))
		manager.sessions[key] = id
	}
	manager.commands = append(manager.commands, command)
	return artifactingress.CreateResult{Session: artifactingress.Session{ID: id}, Replayed: replayed}, nil
}

func (manager *editInputManager) GetSession(context.Context, intake.AuthenticatedClient, string) (artifactingress.Session, error) {
	return artifactingress.Session{}, artifactingress.ErrNotFound
}

func (manager *editInputManager) Upload(ctx context.Context, _ intake.AuthenticatedClient, command artifactingress.UploadCommand) (artifactingress.Session, error) {
	if manager.beforeUpload != nil {
		if err := manager.beforeUpload(ctx); err != nil {
			return artifactingress.Session{}, err
		}
	}
	if manager.uploadError != nil {
		return artifactingress.Session{}, manager.uploadError
	}
	content, err := io.ReadAll(command.Body)
	if err != nil {
		return artifactingress.Session{}, err
	}
	if err := ctx.Err(); err != nil {
		return artifactingress.Session{}, err
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if prior, exists := manager.contents[command.SessionID]; exists && !bytes.Equal(prior, content) {
		return artifactingress.Session{}, &artifactingress.Fault{Kind: artifactingress.FaultConflict, Message: "changed input bytes"}
	}
	manager.contents[command.SessionID] = content
	return artifactingress.Session{Status: artifactingress.StatusCompleted, ArtifactID: "art_" + command.SessionID}, nil
}

func (manager *editInputManager) sessionCount() int {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return len(manager.sessions)
}
func (manager *editInputManager) artifactBytes(id string) []byte {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return bytes.Clone(manager.contents[strings.TrimPrefix(id, "art_")])
}
