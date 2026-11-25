package jsonimagein

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestStructuredIngressUsesIRAndNativeResponse(t *testing.T) {
	for _, tc := range []struct {
		v                       codec.Vendor
		path, body, resultField string
	}{
		{codec.Wan, "/services/aigc/multimodal-generation/generation", `{"model":"public","input":{"messages":[{"role":"user","content":[{"text":"cat"},{"image":"https://images.example/reference.png"}]}]},"parameters":{"n":1,"watermark":false}}`, "output"},
		{codec.Imagen, "/models/public:predict", `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":1,"addWatermark":false}}`, "predictions"},
		{codec.Ideogram, "/public/generate", `{"text_prompt":"cat","enable_copyright_detection":false}`, "data"},
	} {
		t.Run(string(tc.v), func(t *testing.T) {
			h, f := imageHandler(t, tc.v, []string{tc.v.Protocol()}, Options{})
			r := httptest.NewRequest("POST", tc.v.ClientPrefix()+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer test")
			r.Header.Set("Api-Key", "test")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if f.calls != 1 || f.command.CanonicalRequest.PublicModelID != "public" || f.command.CanonicalRequest.ImageContract == nil {
				t.Fatal("IR admission missing")
			}
			var body map[string]json.RawMessage
			if json.Unmarshal(w.Body.Bytes(), &body) != nil || body[tc.resultField] == nil {
				t.Fatal("wrong response envelope")
			}
			if tc.v == codec.Imagen && !strings.Contains(w.Body.String(), `"bytesBase64Encoded":"AQID"`) {
				t.Fatal("missing verified base64 output")
			}
			if tc.v == codec.Wan && len(f.command.InputPreparations) != 1 {
				t.Fatal("missing image preparation")
			}
			if tc.v == codec.Ideogram {
				var created string
				if json.Unmarshal(body["created"], &created) != nil || !strings.Contains(created, "T") {
					t.Fatal("invalid native timestamp")
				}
			}
			denied, df := imageHandler(t, tc.v, []string{"OPENAI"}, Options{})
			r = httptest.NewRequest("POST", tc.v.ClientPrefix()+tc.path, strings.NewReader("invalid JSON"))
			r.Header.Set("Authorization", "Bearer test")
			r.Header.Set("Api-Key", "test")
			w = httptest.NewRecorder()
			denied.ServeHTTP(w, r)
			if w.Code != 403 || df.calls != 0 {
				t.Fatal("permission checked after body")
			}
		})
	}
}

func TestIdeogramMultipartRemixMaterializesImageBeforeIRAdmission(t *testing.T) {
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("text_prompt", "cat")
	_ = m.WriteField("image_weight", "0")
	_ = m.WriteField("enable_copyright_detection", "false")
	p, err := m.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="reference.png"`}, "Content-Type": {"image/png"}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = p.Write([]byte{1, 2, 3})
	_ = m.Close()
	store := &inlineStore{}
	h, f := imageHandler(t, codec.Ideogram, []string{codec.Ideogram.Protocol()}, Options{InputIngress: store})
	r := httptest.NewRequest(http.MethodPost, codec.Ideogram.ClientPrefix()+"/public/remix", &b)
	r.Header.Set("Api-Key", "test")
	r.Header.Set("Content-Type", m.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	c := f.command.CanonicalRequest.ImageContract
	if store.uploads != 1 || c.Assets[0].Source.ArtifactID != "art-input" || c.Operation != "edit" {
		t.Fatal("multipart media not materialized into IR")
	}
	if !strings.Contains(string(c.Extensions[0].Value), `"image_weight":0`) || !strings.Contains(string(c.Extensions[0].Value), `"enable_copyright_detection":false`) {
		t.Fatal("lost typed form values")
	}
}
