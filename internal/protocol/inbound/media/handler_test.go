package media

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
)

func TestHandlerServesSignedImageAndHead(t *testing.T) {
	t.Parallel()

	store, err := objectstorelocal.NewWithConfig(objectstorelocal.Config{
		Root:           filepath.Join(t.TempDir(), "objects"),
		PublicEndpoint: "http://media.example.test",
		SigningKey:     []byte("test-signing-key"),
	})
	if err != nil {
		t.Fatalf("NewWithConfig() error = %v", err)
	}
	content := testPNG(t)
	const key = "tenants/t/jobs/j/outputs/0000-image.png"
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: bytes.NewReader(content), MaxBytes: 1 << 20}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	signed, err := store.PresignGet(context.Background(), key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	parsed, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	handler, err := NewHandler(store, store)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, parsed.String(), nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET Content-Type = %q", response.Header().Get("Content-Type"))
	}
	if !bytes.Equal(response.Body.Bytes(), content) {
		t.Fatalf("GET body differs from stored image")
	}

	head := httptest.NewRequest(http.MethodHead, parsed.String(), nil)
	headResponse := httptest.NewRecorder()
	handler.ServeHTTP(headResponse, head)
	if headResponse.Code != http.StatusOK || headResponse.Body.Len() != 0 {
		t.Fatalf("HEAD = %d with %d body bytes", headResponse.Code, headResponse.Body.Len())
	}
	if headResponse.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("HEAD Content-Type = %q", headResponse.Header().Get("Content-Type"))
	}
}

func TestHandlerServesSignedSVGWithCSPSandbox(t *testing.T) {
	t.Parallel()

	store, err := objectstorelocal.NewWithConfig(objectstorelocal.Config{
		Root:           filepath.Join(t.TempDir(), "objects"),
		PublicEndpoint: "http://media.example.test",
		SigningKey:     []byte("test-signing-key"),
	})
	if err != nil {
		t.Fatalf("NewWithConfig() error = %v", err)
	}
	content := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 128"><circle cx="64" cy="64" r="48" fill="#2563eb"/></svg>`)
	const key = "tenants/t/jobs/j/outputs/0000-vector"
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: bytes.NewReader(content), MaxBytes: 1 << 20}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	signed, err := store.PresignGet(context.Background(), key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	handler, err := NewHandler(store, store)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, signed.URL, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Content-Type") != artifact.SVGMediaType {
		t.Fatalf("GET Content-Type = %q, want %q", response.Header().Get("Content-Type"), artifact.SVGMediaType)
	}
	if response.Header().Get("Content-Security-Policy") != artifact.SVGContentSecurityPolicy {
		t.Fatalf("GET CSP = %q, want %q", response.Header().Get("Content-Security-Policy"), artifact.SVGContentSecurityPolicy)
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET X-Content-Type-Options = %q", response.Header().Get("X-Content-Type-Options"))
	}
	if !bytes.Equal(response.Body.Bytes(), content) {
		t.Fatalf("GET body differs from stored SVG")
	}
}

func TestHandlerRejectsInvalidExpiredAndUnsafeCapabilities(t *testing.T) {
	t.Parallel()

	store, err := objectstorelocal.NewWithConfig(objectstorelocal.Config{
		Root:           filepath.Join(t.TempDir(), "objects"),
		PublicEndpoint: "http://media.example.test",
		SigningKey:     []byte("test-signing-key"),
	})
	if err != nil {
		t.Fatalf("NewWithConfig() error = %v", err)
	}
	handler, err := NewHandler(store, store)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	cases := []struct {
		name   string
		target string
		status int
	}{
		{name: "wrong signature", target: Path + "?scheme=" + signatureScheme + "&key=objects%2Fimage.png&expires=4102444800&signature=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", status: http.StatusForbidden},
		{name: "expired", target: Path + "?scheme=" + signatureScheme + "&key=objects%2Fimage.png&expires=1&signature=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", status: http.StatusGone},
		{name: "unsafe key", target: Path + "?scheme=" + signatureScheme + "&key=..%2Fsecret&expires=4102444800&signature=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", status: http.StatusForbidden},
		{name: "wrong method", target: Path + "?scheme=" + signatureScheme + "&key=objects%2Fimage.png&expires=4102444800&signature=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", status: http.StatusMethodNotAllowed},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			method := http.MethodGet
			if testCase.name == "wrong method" {
				method = http.MethodPost
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(method, testCase.target, nil))
			if response.Code != testCase.status {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, testCase.status, response.Body.String())
			}
		})
	}
}

func TestHandlerReturnsNotFoundForMissingObject(t *testing.T) {
	t.Parallel()

	store, err := objectstorelocal.NewWithConfig(objectstorelocal.Config{
		Root:           filepath.Join(t.TempDir(), "objects"),
		PublicEndpoint: "http://media.example.test",
		SigningKey:     []byte("test-signing-key"),
	})
	if err != nil {
		t.Fatalf("NewWithConfig() error = %v", err)
	}
	const key = "tenants/t/missing.png"
	signed, err := store.PresignGet(context.Background(), key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	handler, err := NewHandler(store, store)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, signed.URL, nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing object status = %d, body = %s", response.Code, response.Body.String())
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	imageValue := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageValue.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imageValue); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buffer.Bytes()
}
