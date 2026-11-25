package openaiin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestCreateImageHTTPReportsRequestFieldsForIntakeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct{ param, want string }{
		{"output.width", "size"},
		{"output.height", "size"},
		{"output.aspect_ratio", "size"},
		{"output.count", "n"},
		{"output.quality", "quality"},
		{"provider_options.response_format", "response_format"},
		{"provider_options.style", "style"},
		{"provider_options.background", "background"},
		{"provider_options.output_format", "output_format"},
		{"provider_options.output_compression", "output_compression"},
		{"provider_options.moderation", "moderation"},
		{"provider_options.user", "user"},
		{"model", "model"},
		{"provider_options.custom_field", "provider_options.custom_field"},
		{"provider.adapter_revision", "provider.adapter_revision"},
		{"", ""},
	}
	for _, test := range tests {
		t.Run(test.param, func(t *testing.T) {
			t.Parallel()
			creator := &recordingCreator{err: &intake.Fault{
				Kind: intake.FaultUnprocessable, Code: "unsupported_model_capability",
				Message: "The Public Model does not support this request", Param: test.param,
			}}
			controller := &recordingController{job: completedJob()}
			handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), defaultHandlerOptions())
			response := performImageCreate(t, handler, "m2a_live_openai", "idem-parameter-error", `{
				"model":"image-pro","prompt":"a cat","n":2,"size":"1024x1024","quality":"high",
				"response_format":"b64_json","style":"natural","background":"transparent",
				"output_format":"png","output_compression":75,"moderation":"low","user":"caller"
			}`)
			assertOpenAIError(t, response, http.StatusUnprocessableEntity, "unsupported_model_capability")
			assertOpenAIErrorParam(t, response, test.want)
			controller.mu.Lock()
			defer controller.mu.Unlock()
			if controller.getCalls != 0 {
				t.Fatal("rejected request entered the native wait lifecycle")
			}
		})
	}
}

func TestEditImageHTTPReportsRequestFieldsForExecutionAndIntakeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, param, want string
		intakeFailure     bool
	}{
		{name: "model count", param: "output.count", want: "n", intakeFailure: true},
		{name: "model mask", param: "input.mask", want: "mask", intakeFailure: true},
		{name: "provider dimensions", param: "output.width", want: "size"},
		{name: "provider output format", param: "provider_options.output_format", want: "output_format"},
		{name: "provider unknown option", param: "provider_options.custom_field", want: "provider_options.custom_field"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			creator := &recordingCreator{result: acceptedJob()}
			controller := editController()
			status, code := http.StatusBadRequest, provider.UnsupportedProviderCapabilityCode
			if test.intakeFailure {
				status, code = http.StatusUnprocessableEntity, "unsupported_model_capability"
				creator.err = &intake.Fault{Kind: intake.FaultUnprocessable, Code: code,
					Message: "The Public Model does not support this request", Param: test.param}
			} else {
				controller.job.Snapshot.Status = job.StatusFailed
				controller.job.Result = nil
				controller.job.Error = &jobcontrol.PublicError{Code: code, Type: "invalid_request_error",
					Message: "The Provider cannot encode this request", Param: test.param}
			}
			options := defaultHandlerOptions()
			options.InputIngress = &editInputManager{}
			handler, _ := newOpenAIHTTPFixture(t, creator, controller, defaultWaitConfig(), options)
			body, contentType := editMultipart(t,
				editField("model", "image-pro"), editField("prompt", "edit this"),
				editField("n", "2"), editField("size", "1024x1024"), editField("output_format", "png"),
				editUpload("image", "image.png", "image/png", editPNG(t, 2, 2, 20)),
				editUpload("mask", "mask.png", "image/png", editPNG(t, 2, 2, 0)),
			)
			response := serveEdit(handler, newEditRequest(body, contentType, "edit-parameter-error"))
			assertOpenAIError(t, response, status, code)
			assertOpenAIErrorParam(t, response, test.want)
		})
	}
}

func assertOpenAIErrorParam(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body generated.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode OpenAI error: %v", err)
	}
	if want == "" {
		if body.Error.Param != nil {
			t.Fatalf("error param = %q, want absent", *body.Error.Param)
		}
		return
	}
	if body.Error.Param == nil || *body.Error.Param != want {
		t.Fatalf("error param = %v, want %q; body=%s", body.Error.Param, want, response.Body.String())
	}
}
