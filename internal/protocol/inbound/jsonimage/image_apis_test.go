package jsonimagein

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestAdditionalImageEntrypointsAndKeyPolicy(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Flux, codec.Stability, codec.Hunyuan, codec.Zhipu, codec.MiniMax} {
		t.Run(string(v), func(t *testing.T) {
			path, body := v.ClientPrefix()+"/images/generations", `{"model":"public","prompt":"cat"}`
			switch v {
			case codec.Flux:
				path = v.ClientPrefix() + "/public"
			case codec.Stability:
				path = v.ClientPrefix() + "/stable-image/generate/public"
			case codec.Hunyuan:
				path, body = v.ClientPrefix()+"/models/public", `{"Prompt":"cat","Num":1,"Revise":0}`
			case codec.MiniMax:
				path, body = v.ClientPrefix()+"/image_generation", `{"model":"public","prompt":"cat","response_format":"base64"}`
			}
			request := func(h http.Handler, method, path, body, action string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer test")
				r.Header.Set("X-Key", "test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json")
				r.Header.Set("X-TC-Version", codec.HunyuanVersion)
				r.Header.Set("X-TC-Action", action)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			h, f := imageHandler(t, v, []string{v.Protocol()}, Options{})
			w := request(h, "POST", path, body, codec.HunyuanSubmitAction)
			if w.Code != 200 || f.calls != 1 || f.command.CanonicalRequest.ImageContract == nil || f.command.CanonicalRequest.NativeRequest != nil || f.command.CanonicalRequest.PublicModelID != "public" || f.command.ClientProtocol != Identity(v) {
				t.Fatalf("invalid intake: %d %s", w.Code, w.Body.String())
			}
			if v == codec.Flux || v == codec.Hunyuan {
				if f.releases != 0 || !strings.Contains(w.Body.String(), "job-image") {
					t.Fatal("async submission waited or lost task identity")
				}
				method, queryPath, queryBody := "POST", path, `{"JobId":"job-image"}`
				if v == codec.Flux {
					var ack struct {
						URL string `json:"polling_url"`
					}
					_ = json.Unmarshal(w.Body.Bytes(), &ack)
					if !strings.HasPrefix(ack.URL, "http://example.com/") {
						t.Fatal("polling URL must be directly usable", ack.URL)
					}
					method, queryPath, queryBody = "GET", ack.URL, ""
				}
				w = request(h, method, queryPath, queryBody, codec.HunyuanPollAction)
				if w.Code != 200 || !strings.Contains(w.Body.String(), "https://host.example/art-output") || f.calls != 1 || f.releases != 1 {
					t.Fatalf("query did not project stored artifact: %d %s", w.Code, w.Body.String())
				}
				if v == codec.Hunyuan && request(h, method, strings.Replace(queryPath, "public", "other", 1), queryBody, codec.HunyuanPollAction).Code != 404 {
					t.Fatal("wrong model can query task")
				}
				f.current.Snapshot.Status = job.StatusRunning
				w = request(h, method, queryPath, queryBody, codec.HunyuanPollAction)
				if w.Code != 200 || strings.Contains(w.Body.String(), "art-output") || f.calls != 1 {
					t.Fatal("pending query created a job or returned final media")
				}
			} else {
				want := "https://host.example/art-output"
				if v == codec.MiniMax {
					want = `"image_base64":["AQID"]`
				}
				if v == codec.Stability {
					want = `"image":"AQID"`
				}
				if !strings.Contains(w.Body.String(), want) || f.releases != 1 {
					t.Fatal("native result lost", w.Body.String())
				}
			}
			denied, df := imageHandler(t, v, []string{"OPENAI"}, Options{})
			if r := request(denied, "POST", path, body, codec.HunyuanSubmitAction); r.Code != 403 || df.calls != 0 {
				t.Fatal("key format policy bypassed", r.Code)
			}
		})
	}
}

func TestStabilityMultipartAndBinaryDelivery(t *testing.T) {
	h, f := imageHandler(t, codec.Stability, []string{codec.Stability.Protocol()}, Options{})
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("prompt", "cat")
	_ = form.WriteField("seed", "0")
	_ = form.Close()
	r := httptest.NewRequest("POST", codec.Stability.ClientPrefix()+"/stable-image/generate/public", &body)
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Accept", "image/*")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), []byte{1, 2, 3}) || f.command.CanonicalRequest.ImageContract.Generation.Seed.Mode != "auto" || f.releases != 1 {
		t.Fatalf("bad multipart/binary lifecycle: %d %s", w.Code, w.Body.String())
	}
}
