package jsonimage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestMiniMaxReferencesPersistWithoutMediaAndConvert(t *testing.T) {
	body := map[string]json.RawMessage{"model": rawValue("public"), "prompt": rawValue("portrait"), "subject_reference": rawValue([]any{map[string]any{"type": "character", "image_file": "https://input.example/secret.png", "future": false}})}
	refs, err := MiniMax.ImageReferences(body)
	if err != nil || len(refs) != 1 {
		t.Fatal(refs, err)
	}
	r, err := MiniMax.DecodeRequest(body, []media.ArtifactReference{{ArtifactID: "saved-image", MediaType: "image/png"}})
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(r)
	if bytes.Contains(stored, []byte("secret.png")) || r.Operation != media.OperationEdit {
		t.Fatal("media escaped artifact layer")
	}
	var restored media.Request
	_ = json.Unmarshal(stored, &restored)
	for _, v := range []Vendor{MiniMax, Seedream} {
		p, err := v.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: v.AdapterRevision(), UpstreamModelID: "mapped", Request: restored})
		if err != nil || len(p.inputs) != 1 {
			t.Fatal(p, err)
		}
		v.bindImages(&p, []string{"data:image/png;base64,AQID"})
		wire, _ := json.Marshal(p.body)
		if !bytes.Contains(wire, []byte("AQID")) || (v == MiniMax) != bytes.Contains(wire, []byte(`"future":false`)) {
			t.Fatal(string(wire))
		}
	}
}

func TestStabilityCurrentOperationsRestoreFilesAndOptionalValues(t *testing.T) {
	for operation, files := range stabilityOperations {
		t.Run(operation, func(t *testing.T) {
			body := map[string]json.RawMessage{"output_format": rawValue("png"), "future": rawValue(false)}
			if stabilityPrompt(operation) {
				body["prompt"] = rawValue("portrait")
			}
			if operation == "generate/sd3" {
				body["model"], body["mode"] = rawValue("sd3.5-large"), rawValue("image-to-image")
			}
			var inputs []media.ArtifactReference
			for _, field := range stabilityImageFields {
				for _, file := range files {
					if field == file {
						body[file] = rawValue("https://input.example/" + file + ".png")
						inputs = append(inputs, media.ArtifactReference{ArtifactID: file, MediaType: "image/png"})
					}
				}
			}
			r, err := DecodeStabilityRequest(body, inputs, "public", operation)
			if err != nil {
				t.Fatal(err)
			}
			stored, _ := json.Marshal(r)
			if bytes.Contains(stored, []byte("input.example")) {
				t.Fatal("image URL in IR")
			}
			var restored media.Request
			_ = json.Unmarshal(stored, &restored)
			p, err := Stability.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Stability.AdapterRevision(), UpstreamModelID: operation, Request: restored})
			if err != nil || len(p.inputs) != len(files) || p.path != "/stable-image/"+operation {
				t.Fatal(p, err)
			}
			images := make([]string, len(p.inputs))
			for i, ref := range p.inputs {
				images[i] = "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(ref.ArtifactID))
			}
			Stability.bindImages(&p, images)
			p.body = applyPassthrough(t, restored, Stability, p.body)
			wire, contentType, err := Stability.encodeWireBody(p.body)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/", bytes.NewReader(wire))
			req.Header.Set("Content-Type", contentType)
			if err := req.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := req.MultipartForm.RemoveAll(); err != nil {
					t.Errorf("close test resource: %v", err)
				}
			}()
			if req.FormValue("future") != "false" {
				t.Fatal("false lost")
			}
			if _, ok := body["prompt"]; !ok && req.Form.Has("prompt") {
				t.Fatal("invented prompt")
			}
			if operation == "generate/sd3" && req.FormValue("model") != "sd3.5-large" {
				t.Fatal("engine overwritten by route")
			}
			for _, field := range files {
				f, _, err := req.FormFile(field)
				if err != nil {
					t.Fatal(err)
				}
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if string(data) != field {
					t.Fatal("file layout changed", field, string(data))
				}
			}
			if r.Mask != nil && (len(r.Inputs) != len(files)-1 || r.ImageContract.Bindings[len(files)-1].Mask.Channel != "luminance") {
				t.Fatal("mask treated as source image")
			}
		})
	}
}

func TestStabilityDoesNotReinterpretAlphaMask(t *testing.T) {
	s := snapshot(t, Stability, "OPENAI", 1)
	s.Request.Mask = &media.ArtifactReference{ArtifactID: "mask", MediaType: "image/png"}
	s.Request.ImageContract = nil
	if err := s.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	s.UpstreamModelID = "edit/inpaint"
	p, err := Stability.project(s.Capability())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.inputs) != 1 || !strings.Contains(strings.Join(p.warnings, " "), "bindings.") {
		t.Fatal("alpha mask silently treated as luminance", p)
	}
}

func TestStabilityMaskIsOnlySentForItsTargetSource(t *testing.T) {
	body := map[string]json.RawMessage{"prompt": rawValue("paint"), "image": rawValue("first.png"), "subject_image": rawValue("second.png"), "mask": rawValue("mask.png")}
	inputs := []media.ArtifactReference{{ArtifactID: "first", MediaType: "image/png"}, {ArtifactID: "second", MediaType: "image/png"}, {ArtifactID: "mask", MediaType: "image/png"}}
	for _, target := range []int{0, 1} {
		r, err := DecodeStabilityRequest(body, inputs, "public", "edit/inpaint")
		if err != nil {
			t.Fatal(err)
		}
		contract := r.ImageContract
		contract.Extensions = nil // exercise shared mask semantics across formats
		contract.Bindings[2].TargetBindingID = contract.Bindings[target].ID
		r, err = media.RequestFromImageContract(*contract)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Stability.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Stability.AdapterRevision(), UpstreamModelID: "edit/inpaint", Request: r})
		if err != nil {
			t.Fatal(err)
		}
		if (len(p.inputs) == 2) != (target == 0) {
			t.Fatalf("mask sent for wrong source: target %d, inputs %+v", target, p.inputs)
		}
	}
}

func TestCurrentAsyncTasksPersistPollAndReconcileWithoutResubmission(t *testing.T) {
	for _, scenario := range []struct {
		vendor      Vendor
		model, poll string
		status      int
	}{
		{Zhipu, "glm-image", "/async-result/remote-task", 200},
		{Stability, "upscale/creative", "/stable-image/upscale/creative/result/remote-task", 200},
		{Stability, "edit/replace-background-and-relight", "/results/remote-task", 200},
		{Zhipu, "glm-image", "/async-result/remote-task", 202},
		{Stability, "upscale/creative", "/stable-image/upscale/creative/result/remote-task", 202},
		{Stability, "edit/replace-background-and-relight", "/results/remote-task", 202},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", scenario.vendor, scenario.model, scenario.status), func(t *testing.T) {
			submits, polls := 0, 0
			encoded := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get(ZhipuAsyncHeader) != "" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("transport setting leaked or credential lost")
				}
				if r.Method == "POST" {
					submits++
					path := "/stable-image/" + scenario.model
					if scenario.vendor == Zhipu {
						path = ZhipuAsyncPath
					}
					if r.URL.Path != path {
						t.Error(r.URL.Path)
					}
					w.WriteHeader(scenario.status)
					_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
					return
				}
				polls++
				if r.URL.Path != scenario.poll {
					t.Error(r.URL.Path)
				}
				if polls == 1 {
					if scenario.vendor == Stability {
						w.WriteHeader(202)
					}
					_, _ = io.WriteString(w, `{"task_status":"PROCESSING"}`)
					return
				}
				if scenario.vendor == Zhipu {
					_, _ = io.WriteString(w, `{"task_status":"SUCCESS","image_result":[{"url":"https://output.example/image.png"}],"request_id":"provider-private-id"}`)
				} else {
					_, _ = fmt.Fprintf(w, `{"image":%q,"finish_reason":"SUCCESS","seed":0}`, encoded)
				}
			}))
			defer server.Close()
			config := Config{Vendor: scenario.vendor, BaseURL: server.URL, APIKey: "test", Headers: make(http.Header), InputResolver: &inputResolver{}}
			config.Headers.Set(ZhipuAsyncHeader, "enable")
			e, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			s := snapshot(t, scenario.vendor, "OPENAI", 0)
			s.UpstreamModelID = scenario.model
			if scenario.vendor == Stability {
				s = snapshot(t, scenario.vendor, "OPENAI", 1)
				s.UpstreamModelID = scenario.model
			}
			result := e.Submit(t.Context(), s)
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Disposition != provider.SubmissionAccepted {
				t.Fatalf("%+v", result)
			}
			raw, _ := json.Marshal(result.Remote)
			var saved provider.RemoteOperation
			_ = json.Unmarshal(raw, &saved)
			config.Headers = nil // channel edits must not prevent recovering a saved ID
			e, _ = New(config)
			poll := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: saved})
			if poll.Disposition != provider.PollPending {
				t.Fatalf("%+v", poll)
			}
			poll = e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: saved})
			if err := poll.Validate(); err != nil {
				t.Fatal(err)
			}
			if poll.Disposition != provider.PollCompleted {
				t.Fatalf("%+v", poll)
			}
			closeCompletion(poll.Completion)
			_ = e.Reconcile(t.Context(), provider.ReconciliationRequest{Execution: s})
			if submits != 1 || polls != 2 {
				t.Fatal("recovery resubmitted", submits, polls)
			}
		})
	}
}

func TestZhipuTerminalFailureWithErrorIsNotAmbiguous(t *testing.T) {
	var polls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
			return
		}
		polls++
		_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"FAIL","error":{"code":"CONTENT_FILTERED","message":"prompt was rejected"}}`)
	}))
	defer server.Close()

	config := Config{
		Vendor:        Zhipu,
		BaseURL:       server.URL,
		APIKey:        "test",
		Headers:       make(http.Header),
		InputResolver: &inputResolver{},
	}
	config.Headers.Set(ZhipuAsyncHeader, "enable")
	e, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot(t, Zhipu, "OPENAI", 0)
	s.UpstreamModelID = "glm-image"
	submission := e.Submit(t.Context(), s)
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil {
		t.Fatalf("submission = %+v", submission)
	}
	poll := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: *submission.Remote})
	if poll.Disposition != provider.PollFailed || poll.Failure == nil || poll.Failure.Code != "zhipu_generation_failed" {
		t.Fatalf("poll = %+v", poll)
	}
	if polls != 1 {
		t.Fatalf("poll count = %d", polls)
	}
}

func TestStabilityAsyncContentFilteredCompletesWithWarning(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(imageBytes(t, "png"))
	polls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
			return
		}
		polls++
		if polls == 1 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = fmt.Fprintf(w, `{"image":%q,"finish_reason":"CONTENT_FILTERED","seed":0}`, encoded)
	}))
	defer server.Close()
	e, err := New(Config{Vendor: Stability, BaseURL: server.URL, APIKey: "test", InputResolver: &inputResolver{}})
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot(t, Stability, "OPENAI", 1)
	s.UpstreamModelID = "upscale/creative"
	submission := e.Submit(t.Context(), s)
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil {
		t.Fatalf("submission = %+v", submission)
	}
	poll := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: *submission.Remote})
	if poll.Disposition != provider.PollPending {
		t.Fatalf("pending poll = %+v", poll)
	}
	poll = e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: *submission.Remote})
	if poll.Disposition != provider.PollCompleted || poll.Completion == nil {
		t.Fatalf("completed poll = %+v", poll)
	}
	defer closeCompletion(poll.Completion)
	if !strings.Contains(strings.Join(poll.Completion.Warnings, "\n"), "CONTENT_FILTERED") {
		t.Fatalf("warnings = %v", poll.Completion.Warnings)
	}
}

func TestStabilityAsyncContentModeration403IsFailed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"id":"remote-task","task_status":"PROCESSING"}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"name":"content_moderation","message":"blocked"}`)
	}))
	defer server.Close()
	e, err := New(Config{Vendor: Stability, BaseURL: server.URL, APIKey: "test", InputResolver: &inputResolver{}})
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot(t, Stability, "OPENAI", 1)
	s.UpstreamModelID = "upscale/creative"
	submission := e.Submit(t.Context(), s)
	if submission.Disposition != provider.SubmissionAccepted || submission.Remote == nil {
		t.Fatalf("submission = %+v", submission)
	}
	poll := e.Poll(t.Context(), provider.OperationContext{Execution: s, Remote: *submission.Remote})
	if poll.Disposition != provider.PollFailed || poll.Failure == nil || poll.Failure.Class != provider.FailureInvalidRequest || poll.Failure.Code != "stability_content_moderation" {
		t.Fatalf("poll = %+v", poll)
	}
}
