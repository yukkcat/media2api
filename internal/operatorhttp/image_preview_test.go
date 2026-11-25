package operatorhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestImagePreviewUsesAuthenticatedProductionCodecs(t *testing.T) {
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	path := "/operator/v1/image-conversions/preview"
	body := `{"client_protocol":"OPENAI","provider_protocol":"GEMINI","public_model":"image-demo","upstream_model":"gemini-2.5-flash-image","request":{"model":"image-demo","prompt":"draw a lake","n":1}}`
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized=%d", unauthorized.Code)
	}
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"compatible":true`) || !strings.Contains(response.Body.String(), `"contents"`) || !strings.Contains(response.Body.String(), `"image_request"`) {
		t.Fatalf("preview=%d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(strings.Replace(body, `"n":1`, `"n":2`, 1)))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"omitted_fields"`) || !strings.Contains(response.Body.String(), `"compatible":true`) {
		t.Fatalf("omitted=%d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(strings.Replace(body, `"provider_protocol":"GEMINI"`, `"provider_protocol":"UNKNOWN"`, 1)))
	if response.Code != 400 {
		t.Fatalf("invalid protocol=%d %s", response.Code, response.Body)
	}
}

func TestImageResponsePreviewContract(t *testing.T) {
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	path := "/operator/v1/image-conversions/preview"
	body := `{"direction":"response","client_protocol":"MEDIA2API","provider_protocol":"OPENAI","public_model":"image-demo","upstream_model":"upstream-image","provider_response":{"data":[{"url":"https://preview.invalid/artifacts/preview-image-1.png"}]}}`
	response := performAuthorized(handler, http.MethodPost, path, strings.NewReader(body))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"compatible":true`) || !strings.Contains(response.Body.String(), `"image_result"`) || !strings.Contains(response.Body.String(), `"client_response"`) {
		t.Fatalf("response preview=%d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(strings.Replace(body, `"direction":"response"`, `"direction":"other"`, 1)))
	if response.Code != 400 {
		t.Fatalf("invalid direction=%d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(strings.Replace(body, `"direction":"response"`, `"direction":"request"`, 1)))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"stage":"input"`) {
		t.Fatalf("missing request=%d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, path, strings.NewReader(strings.Replace(body, `https://preview.invalid/artifacts/preview-image-1.png`, `http://127.0.0.1:1/private`, 1)))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"stage":"response_decode"`) {
		t.Fatalf("external image=%d %s", response.Code, response.Body)
	}
}
