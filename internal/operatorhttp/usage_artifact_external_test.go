package operatorhttp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type usageExternalFetchFunc func(context.Context, string) (artifactfetch.Result, error)

func (fetch usageExternalFetchFunc) Open(ctx context.Context, url string) (artifactfetch.Result, error) {
	return fetch(ctx, url)
}

func TestUsageImageExternalOnlyFetchesAfterAuthorizedLookup(t *testing.T) {
	body := testUsagePNG(t)
	const rawURL = "https://cdn.example/picture?signature=private"
	options, reader, _ := usageImageOptions(body)
	reader.object = controlplane.UsageArtifactObject{ExternalURL: rawURL}
	options.UsageArtifactStore = nil
	options.UsageArtifactMaxBytes = int64(len(body))
	options.UsageImageStagingMaxBytes = options.UsageArtifactMaxBytes
	options.UsageImageValidator, _ = artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxDimension: 8, MaxPixels: 64})
	calls := 0
	options.UsageExternalImages = usageExternalFetchFunc(func(ctx context.Context, url string) (artifactfetch.Result, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok || url != rawURL {
			t.Fatal("expected bounded fetch of the scoped image")
		}
		return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(body)), ContentLength: -1, MediaType: "image/png"}, nil
	})
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, usageImagePath(), nil))
	if unauthorized.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("status=%d fetches=%d", unauthorized.Code, calls)
	}
	reader.err = controlplane.ErrUsageArtifactNotFound
	if got := performAuthorized(handler, http.MethodGet, usageImagePath(), nil); got.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("not found: status=%d fetches=%d", got.Code, calls)
	}
	reader.err = nil
	for _, download := range []bool{false, true} {
		path, disposition := usageImagePath(), "inline"
		if download {
			path, disposition = path+"?download=true", "attachment"
		}
		got := performAuthorized(handler, http.MethodGet, path, nil)
		if got.Code != http.StatusOK || !bytes.Equal(body, got.Body.Bytes()) || got.Header().Get("Content-Type") != "image/png" ||
			got.Header().Get("Content-Disposition") != disposition+`; filename="`+usageImageArtifactID+`.png"` ||
			got.Header().Get("Content-Length") != strconv.Itoa(len(body)) || got.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d headers=%v bytes=%d", got.Code, got.Header(), got.Body.Len())
		}
	}
	if calls != 2 {
		t.Fatalf("wanted one fetch per viewing request, got %d", calls)
	}
}

func TestExternalUsageImagesShareBudgetUntilDeliveryEnds(t *testing.T) {
	body := testUsagePNG(t)
	size := int64(len(body))
	validator, _ := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxDimension: 8, MaxPixels: 64})
	for _, tc := range []struct {
		name           string
		length, budget int64
	}{
		{"declared size", size, 2 * size},
		{"chunked", -1, 2 * 64 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := Adapter{usageExternalImages: usageExternalFetchFunc(func(context.Context, string) (artifactfetch.Result, error) {
				return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(body)), ContentLength: tc.length, MediaType: "image/png"}, nil
			}), usageImageValidator: validator, usageArtifactMaxBytes: tc.budget, usageImageStaging: &usageImageStaging{limit: tc.budget}}
			read := func() generated.GetUsageArtifactContentResponseObject {
				got, err := adapter.readExternalUsageImage(t.Context(), generated.GetUsageArtifactContentRequestObject{}, "https://cdn.example/preview")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			first, second, excess := read(), read(), read()
			deliver := func(result generated.GetUsageArtifactContentResponseObject, status int) {
				w := httptest.NewRecorder()
				if err := result.VisitGetUsageArtifactContentResponse(w); err != nil || w.Code != status {
					t.Fatalf("status=%d, want %d, err=%v", w.Code, status, err)
				}
			}
			deliver(excess, http.StatusServiceUnavailable)
			deliver(first, http.StatusOK)
			deliver(read(), http.StatusOK)
			deliver(second, http.StatusOK)
			if adapter.usageImageStaging.used != 0 {
				t.Fatal("delivery leaked its memory budget")
			}
		})
	}
}

func TestUsageImageExternalNeverReturnsUnverifiedBytesOrURL(t *testing.T) {
	png := testUsagePNG(t)
	size := int64(len(png))
	for _, tc := range []struct {
		name      string
		body      []byte
		declared  int64
		mediaType string
		failure   bool
	}{
		{"oversized chunked body", append(bytes.Clone(png), 0), -1, "image/png", false},
		{"oversized declaration", png, size + 1, "image/png", false},
		{"truncated body", png[:len(png)-1], size, "image/png", false},
		{"inconsistent declared MIME", png, size, "image/jpeg", false},
		{"non-image", []byte("arbitrary bytes"), -1, "image/png", false},
		{"image signature only", png[:8], 8, "image/png", false},
		{"unavailable URL", nil, 0, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, reader, store := usageImageOptions(png)
			reader.object = controlplane.UsageArtifactObject{ExternalURL: "https://cdn.example/image?signature=private"}
			options.UsageArtifactMaxBytes, options.UsageImageStagingMaxBytes = size, size
			options.UsageImageValidator, _ = artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxDimension: 8, MaxPixels: 64})
			calls := 0
			options.UsageExternalImages = usageExternalFetchFunc(func(_ context.Context, url string) (artifactfetch.Result, error) {
				calls++
				if calls == 1 {
					if tc.failure {
						return artifactfetch.Result{}, errors.New(url)
					}
					return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(tc.body)), ContentLength: tc.declared, MediaType: tc.mediaType}, nil
				}
				return artifactfetch.Result{Body: io.NopCloser(bytes.NewReader(png)), ContentLength: size, MediaType: "image/png"}, nil
			})
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
			bad := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
			if bad.Code != http.StatusServiceUnavailable || strings.Contains(bad.Body.String(), "signature") || store.opens != 0 {
				t.Fatalf("status=%d opens=%d", bad.Code, store.opens)
			}
			next := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
			if next.Code != http.StatusOK || !bytes.Equal(next.Body.Bytes(), png) {
				t.Fatalf("failed fetch retained capacity: %d", next.Code)
			}
		})
	}
}
