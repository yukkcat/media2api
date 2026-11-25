package jsonimagein

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestRecraftMultipartPreservesMixedStyleReferences(t *testing.T) {
	for _, filesFirst := range []bool{false, true} {
		var wire bytes.Buffer
		form := multipart.NewWriter(&wire)
		writeURLs := func() { _ = form.WriteField("style_reference_urls", `["https://input.example/style.png"]`) }
		writeFiles := func() {
			for _, name := range []string{"first.png", "second.png"} {
				h := textproto.MIMEHeader{}
				h.Set("Content-Disposition", `form-data; name="style_references"; filename="`+name+`"`)
				h.Set("Content-Type", "image/png")
				part, _ := form.CreatePart(h)
				_, _ = part.Write([]byte(name))
			}
		}
		if filesFirst {
			writeFiles()
			writeURLs()
		} else {
			writeURLs()
			writeFiles()
		}
		_ = form.Close()
		r := httptest.NewRequest("POST", "/", &wire)
		r.Header.Set("Content-Type", form.FormDataContentType())
		a := adapter{vendor: codec.Recraft, options: Options{MaxBodyBytes: 1 << 20, MaxArtifactBytes: 1 << 20}}
		body, err := a.readBody(r, "multipart/form-data")
		if err != nil {
			t.Fatal(err)
		}
		refs, err := codec.Recraft.ImageReferences(body)
		if err != nil || len(refs) != 3 || refs[0] != "https://input.example/style.png" || refs[1] == refs[2] {
			t.Fatal("style inputs were overwritten", refs, err)
		}
	}
}

func TestRecraftImageToImageRequiresItsSourceImage(t *testing.T) {
	h, f := imageHandler(t, codec.Recraft, []string{codec.Recraft.Protocol()}, Options{})
	for _, body := range []string{`{"prompt":"p"}`, `{"prompt":"p","style_reference_urls":["https://input.example/style.png"]}`} {
		r := httptest.NewRequest("POST", codec.Recraft.ClientPrefix()+"/images/imageToImage", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || f.calls != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestFireflyUploadThenNativeAsyncThroughIR(t *testing.T) {
	store := &inlineStore{}
	h, f := imageHandler(t, codec.Firefly, []string{codec.Firefly.Protocol()}, Options{InputIngress: store})
	data, _ := base64.StdEncoding.DecodeString(previewassets.Samples()[0].Base64)
	call := func(method, path, contentType string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, codec.Firefly.ClientPrefix()+path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("x-model-version", "image5")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	upload := call("POST", "/v2/storage/image", "image/png", data)
	if upload.Code != 200 || !strings.Contains(upload.Body.String(), `"id":"art-input"`) {
		t.Fatal(upload.Code, upload.Body.String())
	}
	w := call("POST", codec.FireflyGeneratePath, "application/json", []byte(`{"modelId":"public","prompt":"portrait","referenceBlobs":[{"source":{"uploadId":"art-input"},"usage":"general"}]}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `/v3/status/job-image`) || f.calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	ir := f.command.CanonicalRequest
	if ir.ImageContract == nil || len(ir.Inputs) != 1 || ir.Inputs[0].ArtifactID != "art-input" {
		t.Fatal("upload lost from IR")
	}
	encoded, _ := json.Marshal(ir.ImageContract.Extensions)
	if bytes.Contains(encoded, []byte("uploadId")) {
		t.Fatal("upload transport ID in extension")
	}
	for _, status := range []job.Status{job.StatusRunning, job.StatusSucceeded, job.StatusFailed} {
		f.current.Snapshot.Status = status
		w = call("GET", "/v3/status/job-image", "application/json", nil)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if status == job.StatusSucceeded && !strings.Contains(w.Body.String(), `"image":{"url":"https://host.example/art-output"}`) {
			t.Fatal(w.Body.String())
		}
	}
	if f.calls != 1 {
		t.Fatal("query submitted new job")
	}
}

func TestCreativeNativeURLInputsArePreparedBeforeDispatch(t *testing.T) {
	for _, v := range []codec.Vendor{codec.Recraft, codec.Firefly} {
		h, f := imageHandler(t, v, []string{v.Protocol()}, Options{})
		path, body := "/images/imageToImage", `{"model":"public","prompt":"p","image_url":"https://input.example/img.png","strength":0.25}`
		if v == codec.Firefly {
			path = codec.FireflyGeneratePath
			body = `{"modelId":"public","prompt":"p","referenceBlobs":[{"source":{"url":"https://input.example/img.png"}}]}`
		}
		r := httptest.NewRequest(http.MethodPost, v.ClientPrefix()+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("x-model-version", "image5")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || len(f.command.InputPreparations) != 1 || f.command.CanonicalRequest.ImageContract == nil {
			t.Fatal(v, w.Code, w.Body.String())
		}
		stored, _ := json.Marshal(f.command.CanonicalRequest)
		if bytes.Contains(stored, []byte("input.example")) {
			t.Fatal("temporary media in durable request")
		}
	}
}
