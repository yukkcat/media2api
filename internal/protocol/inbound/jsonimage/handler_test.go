package jsonimagein

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

type imageFixture struct {
	jobcontrol.Controller
	command         intake.CreateCommand
	calls, releases int
	current         jobcontrol.Job
	projection      jobcontrol.Projection
}

func (f *imageFixture) CreateJob(_ context.Context, _ intake.AuthenticatedClient, c intake.CreateCommand) (intake.CreateResult, error) {
	f.calls++
	f.command = c
	return intake.CreateResult{Job: intake.JobSnapshot{ID: "job-image"}}, nil
}
func (f *imageFixture) GetJob(_ context.Context, _ intake.AuthenticatedClient, p intake.ClientProtocolIdentity, _ string) (jobcontrol.Job, error) {
	return f.current, nil
}
func (f *imageFixture) ListArtifacts(_ context.Context, _ intake.AuthenticatedClient, _ intake.ClientProtocolIdentity, _ string, projection jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	f.projection = projection
	return jobcontrol.NewArtifactProjectionResult([]jobcontrol.Artifact{{ID: "art-output", MediaType: "image/png", Bytes: []byte{1, 2, 3}, URL: "https://host.example/art-output"}}, func() { f.releases++ }), nil
}

type inlineStore struct {
	artifactingress.Manager
	uploads, creates int
}

func (s *inlineStore) CreateSession(_ context.Context, _ intake.AuthenticatedClient, c artifactingress.CreateCommand) (artifactingress.CreateResult, error) {
	s.creates++
	return artifactingress.CreateResult{Session: artifactingress.Session{ID: "session"}}, nil
}
func (s *inlineStore) Upload(_ context.Context, _ intake.AuthenticatedClient, c artifactingress.UploadCommand) (artifactingress.Session, error) {
	s.uploads++
	_, err := io.ReadAll(c.Body)
	return artifactingress.Session{Status: artifactingress.StatusCompleted, ArtifactID: "art-input"}, err
}

func imageHandler(t *testing.T, v codec.Vendor, allowed []string, opts Options) (http.Handler, *imageFixture) {
	t.Helper()
	result := media.Result{Artifacts: []media.ArtifactResult{{ArtifactID: "art-output", MediaType: "image/png", Width: 1, Height: 1, SizeBytes: 3}}}
	var err error
	result.ImageContract, err = result.NormalizeImageResult()
	if err != nil {
		t.Fatal(err)
	}
	f := &imageFixture{current: jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "job-image", Status: job.StatusSucceeded, CreatedAt: time.Now(), CanonicalRequest: media.Request{PublicModelID: "public"}}, Result: &result}}
	w, err := nativebridge.New(f, nativebridge.Config{MaxConcurrentWaiters: 2, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	principal := intake.AuthenticatedClient{TenantID: "tenant", ClientKeyID: "key", ProtocolMode: "SELECTED", AllowedProtocols: allowed}
	auth := clienthttp.AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) { return principal, nil })
	h, err := NewHandler(v, f, f, w, auth, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	return h, f
}
func perform(h http.Handler, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set("Idempotency-Key", "image-test-0001")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestVendorHTTPGenerationAndEditsUseIR(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Qwen, codec.Seedream, codec.Grok} {
		for _, input := range []string{"none", "https", "inline"} {
			t.Run(string(v)+"/"+input, func(t *testing.T) {
				store := &inlineStore{}
				h, f := imageHandler(t, v, []string{v.Protocol()}, Options{InputIngress: store})
				body := map[string]any{"model": "public", "prompt": "cat", "response_format": "b64_json", "watermark": false}
				path := v.ClientPrefix() + "/images/generations"
				if input != "none" {
					ref := "https://images.example/source.png"
					if input == "inline" {
						ref = "data:image/png;base64," + previewassets.Samples()[0].Base64
					}
					if v == codec.Grok {
						path = v.ClientPrefix() + "/images/edits"
						body["image"] = map[string]string{"url": ref}
					} else {
						body["image"] = ref
					}
				}
				raw, _ := json.Marshal(body)
				response := perform(h, path, string(raw))
				if response.Code != 200 {
					t.Fatalf("status %d: %s", response.Code, response.Body.String())
				}
				r := f.command.CanonicalRequest
				if f.calls != 1 || f.releases != 1 || r.NativeRequest != nil || r.ImageContract == nil || f.command.ClientProtocol != Identity(v) {
					t.Fatal("incorrect ingress lifecycle")
				}
				if !strings.Contains(response.Body.String(), `"b64_json":"AQID"`) {
					t.Fatal("verified result not rendered")
				}
				if input == "https" && (len(f.command.InputPreparations) != 1 || f.command.InputPreparations[0].SourceURL != "https://images.example/source.png") {
					t.Fatal("secure URL preparation lost")
				}
				if input == "inline" && (store.uploads != 1 || r.Inputs[0].ArtifactID != "art-input" || r.ImageContract.Assets[0].Source.ArtifactID != "art-input") {
					t.Fatal("inline IR artifact binding not remapped")
				}
				if input != "none" && r.ImageContract.Operation != "edit" {
					t.Fatal("lost edit operation")
				}
			})
		}
	}
}

func TestVendorHTTPDeniedBeforeBodyOrUploadAndRejectsStreaming(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Qwen, codec.Seedream, codec.Grok} {
		store := &inlineStore{}
		h, f := imageHandler(t, v, []string{"OPENAI"}, Options{InputIngress: store})
		response := perform(h, v.ClientPrefix()+"/images/generations", "not JSON")
		if response.Code != 403 || f.calls != 0 || store.creates != 0 {
			t.Fatal("forbidden protocol reached intake")
		}
		h, f = imageHandler(t, v, []string{v.Protocol()}, Options{InputIngress: store})
		response = perform(h, v.ClientPrefix()+"/images/generations", `{"model":"public","prompt":"cat","stream":true}`)
		if response.Code != 400 || f.calls != 0 || store.creates != 0 {
			t.Fatal("streaming request reached intake")
		}
	}
}

func TestResponseExtensionsCannotOverrideArtifactDelivery(t *testing.T) {
	_, f := imageHandler(t, codec.Seedream, []string{codec.Seedream.Protocol()}, Options{})
	f.current.Result.ImageContract.Extensions = []media.ImageExtension{{Namespace: codec.Seedream.ResultNamespace(), Version: codec.Version, Value: json.RawMessage(`{"fields":{"model":"private-upstream","usage":{"images":1}},"data":[{"url":"https://provider/private","b64_json":"provider-secret","future":false}]}`)}}
	for _, projection := range []jobcontrol.Projection{jobcontrol.ProjectionURL, jobcontrol.ProjectionBase64} {
		response, err := Render(codec.Seedream, f.current, []jobcontrol.Artifact{{ID: "art-output", URL: "https://host/public", Bytes: []byte{1, 2, 3}}}, projection)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(response)
		if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "provider-secret") || !strings.Contains(string(raw), `"future":false`) || !strings.Contains(string(raw), `"model":"public"`) {
			t.Fatalf("unsafe or incomplete projection: %s", raw)
		}
	}
}

func TestVendorHTTPHonorsFrozenDeliveryWithinDownstreamContract(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, mode, delivery, contains string
		vendor                                     codec.Vendor
		projection                                 jobcontrol.Projection
	}{
		{"force URL over explicit Base64", "/images/generations", `{"model":"public","prompt":"cat","response_format":"b64_json"}`, "LOCAL", "FORCE_URL", `"url":"https://host.example/art-output"`, codec.Grok, jobcontrol.ProjectionURL},
		{"local Base64 uses vendor envelope", "/image_generation", `{"model":"public","prompt":"cat"}`, "LOCAL", "FORCE_BASE64", `"image_base64":["AQID"]`, codec.MiniMax, jobcontrol.ProjectionBase64},
		{"native uses requested Base64", "/images/generations", `{"model":"public","prompt":"cat","response_format":"b64_json"}`, "NATIVE", "", `"b64_json":"AQID"`, codec.Grok, jobcontrol.ProjectionBase64},
		{"fixed URL protocol", "/images/generations", `{"model":"public","prompt":"cat"}`, "LOCAL", "FORCE_BASE64", `"url":"https://host.example/art-output"`, codec.Zhipu, jobcontrol.ProjectionURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := imageHandler(t, tc.vendor, []string{tc.vendor.Protocol()}, Options{})
			f.current.MediaPolicy.ResponseFormatMode, f.current.MediaPolicy.Delivery = tc.mode, tc.delivery
			w := perform(h, tc.vendor.ClientPrefix()+tc.path, tc.body)
			if w.Code != http.StatusOK || f.projection != tc.projection || f.releases != 1 || !strings.Contains(w.Body.String(), tc.contains) {
				t.Fatalf("HTTP %d, projection %q, released %d: %s", w.Code, f.projection, f.releases, w.Body.String())
			}
		})
	}
}
