package jsonimagein

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestCurrentReferenceInputsUseArtifactsAndSeparateMask(t *testing.T) {
	for _, inline := range []bool{false, true} {
		for _, v := range []codec.Vendor{codec.Stability, codec.MiniMax} {
			t.Run(string(v)+map[bool]string{true: "inline", false: "url"}[inline], func(t *testing.T) {
				store := &inlineStore{}
				h, f := imageHandler(t, v, []string{v.Protocol()}, Options{InputIngress: store})
				image := "https://input.example/image.png"
				if inline {
					image = "data:image/png;base64," + previewassets.Samples()[0].Base64
				}
				body := map[string]any{"prompt": "portrait"}
				path := v.ClientPrefix() + "/stable-image/edit/inpaint"
				if v == codec.Stability {
					body["image"], body["mask"] = image, image
				} else {
					path = v.ClientPrefix() + "/image_generation"
					body["model"] = "public"
					body["subject_reference"] = []any{map[string]string{"type": "character", "image_file": image}}
				}
				raw, _ := json.Marshal(body)
				r := httptest.NewRequest("POST", path, bytes.NewReader(raw))
				r.Header.Set("Authorization", "Bearer test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Media2API-Model", "public")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				canonical := f.command.CanonicalRequest
				if canonical.PublicModelID != "public" || len(canonical.Inputs) != 1 || canonical.ImageContract == nil {
					t.Fatal("routing or image IR lost")
				}
				if v == codec.Stability {
					if canonical.Mask == nil {
						t.Fatal("missing mask")
					}
					if inline && canonical.Mask.ArtifactID != "art-input" {
						t.Fatal("mask identity not materialized")
					}
					if !inline && (len(f.command.InputPreparations) != 2 || f.command.InputPreparations[1].Role != intake.InputPreparationRoleMask) {
						t.Fatal("mask URL prepared as source")
					}
				}
				ir, _ := json.Marshal(canonical.ImageContract)
				if bytes.Contains(ir, []byte("input.example")) || bytes.Contains(ir, []byte("data:image")) {
					t.Fatal("raw media in IR")
				}
			})
		}
	}
}

func TestVendorHTTPPreservesUpstreamErrorStatus(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		wantStatus int
	}{
		{name: "forbidden", status: http.StatusForbidden, wantStatus: http.StatusForbidden},
		{name: "not found", status: http.StatusNotFound, wantStatus: http.StatusNotFound},
		{name: "unsupported media type", status: http.StatusUnsupportedMediaType, wantStatus: http.StatusUnsupportedMediaType},
		{name: "unprocessable", status: http.StatusUnprocessableEntity, wantStatus: http.StatusUnprocessableEntity},
		{name: "gateway timeout", status: http.StatusGatewayTimeout, wantStatus: http.StatusGatewayTimeout},
		{name: "invalid upstream status", status: http.StatusOK, wantStatus: http.StatusBadGateway},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			vendor := codec.Qwen
			handler, fixture := imageHandler(t, vendor, []string{vendor.Protocol()}, Options{})
			fixture.current = jobcontrol.Job{
				Snapshot: intake.JobSnapshot{ID: "job-image", Status: job.StatusFailed},
				Error:    &jobcontrol.PublicError{Status: test.status, Code: "provider_failed", Message: "Provider rejected the request"},
			}
			response := perform(handler, vendor.ClientPrefix()+"/images/generations", `{"model":"public","prompt":"a lighthouse"}`)
			if response.Code != test.wantStatus {
				t.Fatalf("HTTP status = %d, want %d; body=%s", response.Code, test.wantStatus, response.Body.String())
			}
			var body struct {
				Error map[string]string `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error: %v; body=%s", err, response.Body.String())
			}
			if body.Error["code"] != "provider_failed" || body.Error["message"] != "Provider rejected the request" {
				t.Fatalf("provider error was not preserved: %+v", body.Error)
			}
		})
	}
}

func TestCurrentAsyncCallerSubmitsAndQueriesStoredResult(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Zhipu, codec.Stability} {
		t.Run(string(v), func(t *testing.T) {
			h, f := imageHandler(t, v, []string{v.Protocol()}, Options{})
			path, body := v.ClientPrefix()+codec.ZhipuAsyncPath, `{"model":"public","prompt":"portrait"}`
			query := v.ClientPrefix() + "/async-result/job-image"
			if v == codec.Stability {
				path = v.ClientPrefix() + "/stable-image/upscale/creative"
				body = `{"image":"https://input.example/image.png","prompt":"portrait"}`
				query = v.ClientPrefix() + "/stable-image/upscale/creative/result/job-image"
			}
			w := perform(h, path, body)
			if w.Code != 200 || f.calls != 1 || f.releases != 0 || !strings.Contains(w.Body.String(), "job-image") {
				t.Fatal(w.Code, w.Body.String())
			}
			for _, status := range []job.Status{job.StatusRunning, job.StatusSucceeded, job.StatusReviewRequired, job.StatusFailed} {
				f.current.Snapshot.Status = status
				r := httptest.NewRequest(http.MethodGet, query, nil)
				r.Header.Set("Authorization", "Bearer test")
				r.Header.Set("Accept", "application/json")
				w = httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if f.calls != 1 {
					t.Fatal("query created new job")
				}
				if status == job.StatusRunning && v == codec.Stability && w.Code != 202 {
					t.Fatal("pending must return 202")
				}
				if status == job.StatusSucceeded {
					want := `"image":"AQID"`
					if v == codec.Zhipu {
						want = `"image_result":[{"url":"https://host.example/art-output"}]`
					}
					if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
						t.Fatal(w.Code, w.Body.String())
					}
				}
				if status == job.StatusReviewRequired && w.Code != 503 {
					t.Fatal("uncertain task reported as failed")
				}
			}
			denied, df := imageHandler(t, v, []string{"OPENAI"}, Options{})
			r := httptest.NewRequest("GET", query, nil)
			r.Header.Set("Authorization", "Bearer test")
			w = httptest.NewRecorder()
			denied.ServeHTTP(w, r)
			if w.Code != 403 || df.calls != 0 {
				t.Fatal("key policy bypassed")
			}
		})
	}
}
