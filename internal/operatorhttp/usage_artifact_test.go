package operatorhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/platform/objectstore"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
)

const (
	usageImageJobID      = "job_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	usageImageArtifactID = "art_01ARZ3NDEKTSV4RRFFQ69G5FAY"
)

type usageArtifactReaderStub struct {
	object controlplane.UsageArtifactObject
	err    error
	seen   [3]string
}

func (stub *usageArtifactReaderStub) FindUsageArtifact(_ context.Context, tenant, jobID, artifactID string) (controlplane.UsageArtifactObject, error) {
	stub.seen = [3]string{tenant, jobID, artifactID}
	return stub.object, stub.err
}

type usageImageStoreStub struct {
	body     []byte
	opens    int
	openErr  error
	readErr  error
	closeErr error
}

type usageImageReadCloser struct {
	io.Reader
	closeErr error
}

func (reader usageImageReadCloser) Close() error { return reader.closeErr }

type usageImageErrorReader struct{ err error }

func (reader usageImageErrorReader) Read([]byte) (int, error) { return 0, reader.err }

func (*usageImageStoreStub) Put(context.Context, artifact.PutRequest) (artifact.StoredObject, error) {
	return artifact.StoredObject{}, errors.New("not used")
}

func (stub *usageImageStoreStub) Open(_ context.Context, _ string) (io.ReadCloser, error) {
	stub.opens++
	if stub.openErr != nil {
		return nil, stub.openErr
	}
	var reader io.Reader = bytes.NewReader(stub.body)
	if stub.readErr != nil {
		reader = io.MultiReader(reader, usageImageErrorReader{stub.readErr})
	}
	return usageImageReadCloser{Reader: reader, closeErr: stub.closeErr}, nil
}

func (*usageImageStoreStub) Delete(context.Context, string) error { return errors.New("not used") }

func testUsagePNG(t *testing.T) []byte {
	t.Helper()
	bitmap := image.NewRGBA(image.Rect(0, 0, 1, 1))
	bitmap.Set(0, 0, color.RGBA{R: 255, A: 255})
	var body bytes.Buffer
	if err := png.Encode(&body, bitmap); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func usageImageOptions(body []byte) (Options, *usageArtifactReaderStub, *usageImageStoreStub) {
	reader := &usageArtifactReaderStub{object: controlplane.UsageArtifactObject{
		Store: "local", ObjectKey: "output/test-image", MediaType: "image/png", SizeBytes: int64(len(body)), ChecksumSHA256: sha256.Sum256(body),
	}}
	store := &usageImageStoreStub{body: body}
	return Options{UsageArtifacts: reader, UsageArtifactStore: store, UsageArtifactStoreName: "local", UsageArtifactMaxBytes: 1 << 20}, reader, store
}

func usageImagePath() string {
	return "/operator/v1/tenants/" + testOperatorTenant + "/jobs/" + usageImageJobID + "/artifacts/" + usageImageArtifactID + "/content"
}

type canceledUsageImageReader struct {
	entered, closed  chan struct{}
	enter, closeOnce sync.Once
	closes           atomic.Int32
}

func (reader *canceledUsageImageReader) Read([]byte) (int, error) {
	reader.enter.Do(func() { close(reader.entered) })
	<-reader.closed
	return 0, io.ErrClosedPipe
}

func (reader *canceledUsageImageReader) Close() error {
	reader.closes.Add(1)
	reader.closeOnce.Do(func() { close(reader.closed) })
	return nil
}

type canceledUsageImageStore struct {
	*usageImageStoreStub
	reader *canceledUsageImageReader
}

func (store canceledUsageImageStore) Open(context.Context, string) (io.ReadCloser, error) {
	return store.reader, nil
}

func TestUsageImageCancellationClosesReaderOnceAndReleasesCapacity(t *testing.T) {
	body := testUsagePNG(t)
	options, _, store := usageImageOptions(body)
	stream := &canceledUsageImageReader{entered: make(chan struct{}), closed: make(chan struct{})}
	options.UsageArtifactStore = canceledUsageImageStore{usageImageStoreStub: store, reader: stream}
	options.UsageImageStagingMaxBytes = int64(len(body))
	options.UsageArtifactMaxBytes = int64(len(body))
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, usageImagePath(), nil).WithContext(ctx)
	request.Header.Set("Authorization", "Bearer "+testOperatorToken)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); handler.ServeHTTP(response, request) }()
	select {
	case <-stream.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("image read did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("image read did not stop on cancellation")
	}
	if stream.closes.Load() != 1 || response.Code == http.StatusOK {
		t.Fatalf("canceled read: closes=%d status=%d", stream.closes.Load(), response.Code)
	}
	// A second read must reach the store rather than fail staging admission.
	next := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if next.Code == http.StatusServiceUnavailable {
		t.Fatal("canceled image retained staging capacity")
	}
}

func TestUsageImageRequiresOperatorTokenAndReadsVerifiedOutput(t *testing.T) {
	body := testUsagePNG(t)
	options, reader, store := usageImageOptions(body)
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, usageImagePath(), nil))
	if unauthorized.Code != http.StatusUnauthorized || store.opens != 0 {
		t.Fatalf("unauthorized status=%d opens=%d", unauthorized.Code, store.opens)
	}

	response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), body) {
		t.Fatalf("image status=%d body=%q", response.Code, response.Body.Bytes())
	}
	if response.Header().Get("Content-Type") != "image/png" || response.Header().Get("Content-Disposition") != `inline; filename="`+usageImageArtifactID+`.png"` || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("image headers=%v", response.Header())
	}
	if reader.seen != [3]string{strings.TrimPrefix(testOperatorTenant, "ten_"), strings.TrimPrefix(usageImageJobID, "job_"), strings.TrimPrefix(usageImageArtifactID, "art_")} || store.opens != 1 {
		t.Fatalf("scope=%v opens=%d", reader.seen, store.opens)
	}

	download := performAuthorized(handler, http.MethodGet, usageImagePath()+"?download=true", nil)
	if download.Code != http.StatusOK || download.Header().Get("Content-Disposition") != `attachment; filename="`+usageImageArtifactID+`.png"` {
		t.Fatalf("download status=%d headers=%v", download.Code, download.Header())
	}
}

func TestUsageImageRejectsMissingOrChangedOutput(t *testing.T) {
	body := testUsagePNG(t)
	for _, test := range []struct {
		name   string
		change func(*usageArtifactReaderStub, *usageImageStoreStub)
		opens  int
	}{
		{"different tenant", func(reader *usageArtifactReaderStub, _ *usageImageStoreStub) {
			reader.err = controlplane.ErrUsageArtifactNotFound
		}, 0},
		{"missing object", func(_ *usageArtifactReaderStub, store *usageImageStoreStub) { store.openErr = os.ErrNotExist }, 1},
		{"wrong object store", func(reader *usageArtifactReaderStub, _ *usageImageStoreStub) { reader.object.Store = "other" }, 0},
		{"oversized object", func(reader *usageArtifactReaderStub, _ *usageImageStoreStub) { reader.object.SizeBytes = 1 << 21 }, 0},
		{"changed bytes", func(_ *usageArtifactReaderStub, store *usageImageStoreStub) { store.body[40] ^= 1 }, 1},
		{"truncated bytes", func(_ *usageArtifactReaderStub, store *usageImageStoreStub) {
			store.body = store.body[:len(store.body)-1]
		}, 1},
		{"not an image", func(reader *usageArtifactReaderStub, store *usageImageStoreStub) {
			store.body = bytes.Repeat([]byte("x"), len(body))
			reader.object.ChecksumSHA256 = sha256.Sum256(store.body)
		}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, reader, store := usageImageOptions(append([]byte(nil), body...))
			test.change(reader, store)
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
			response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
			if response.Code != http.StatusNotFound || store.opens != test.opens || strings.Contains(response.Body.String(), "output/test-image") {
				t.Fatalf("status=%d opens=%d body=%s", response.Code, store.opens, response.Body.String())
			}
		})
	}
}

func TestUsageImageReportsObjectStoreFailures(t *testing.T) {
	body := testUsagePNG(t)
	for _, test := range []struct {
		name   string
		change func(*usageImageStoreStub)
	}{
		{"open", func(store *usageImageStoreStub) { store.openErr = errors.New("store unavailable") }},
		{"read", func(store *usageImageStoreStub) { store.readErr = errors.New("stream interrupted") }},
		{"close", func(store *usageImageStoreStub) { store.closeErr = errors.New("stream close failed") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, _, store := usageImageOptions(body)
			test.change(store)
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
			response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
			if response.Code != http.StatusInternalServerError || store.opens != 1 || strings.Contains(response.Body.String(), "output/test-image") {
				t.Fatalf("status=%d opens=%d body=%s", response.Code, store.opens, response.Body.String())
			}
		})
	}
}

func TestUsageImageReturnsUnavailableWithoutObjectStore(t *testing.T) {
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{UsageArtifacts: &usageArtifactReaderStub{}})
	response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestUsageImageReadsRecordedCloudStoreWithoutLocalFallback(t *testing.T) {
	body := testUsagePNG(t)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code></Error>`)
	}))
	t.Cleanup(server.Close)
	config := objectstore.Config{
		LocalRoot: t.TempDir(), LocalPublicEndpoint: "https://local.example.test", LocalSigningKey: []byte("test-local-signing-key"),
		Profiles: map[string]objectstores3.Config{"archive": {
			Endpoint: server.URL, PublicEndpoint: "https://archive.example.test", Bucket: "media2api",
			AccessKey: "test-access", SecretKey: "test-secret", Region: "us-east-1", PathStyle: true,
		}},
	}
	router, err := objectstore.NewRouter(t.Context(), func(context.Context) (objectstore.Config, error) { return config, nil })
	if err != nil {
		t.Fatal(err)
	}
	const key = "objects/usage-image.png"
	if _, err := router.Put(t.Context(), artifact.PutRequest{Key: key, Body: bytes.NewReader(body), MaxBytes: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	options, reader, _ := usageImageOptions(body)
	reader.object.Store = "profile:archive"
	reader.object.ObjectKey = key
	options.UsageArtifactStore = router
	options.UsageArtifactStoreName = "local"
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if response.Code == http.StatusOK || response.Body.Len() == len(body) || requests.Load() == 0 {
		t.Fatalf("cloud read silently used local copy: status=%d bytes=%d probes=%d", response.Code, response.Body.Len(), requests.Load())
	}
}

type blockingImageWriter struct {
	http.ResponseWriter
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (writer *blockingImageWriter) Write(body []byte) (int, error) {
	writer.once.Do(func() { close(writer.entered) })
	<-writer.resume
	return writer.ResponseWriter.Write(body)
}

func TestUsageImageStagingBudgetHeldUntilResponseEnds(t *testing.T) {
	stagingDir := t.TempDir()
	t.Setenv("TMP", stagingDir)
	t.Setenv("TMPDIR", stagingDir)
	body := testUsagePNG(t)
	options, _, store := usageImageOptions(body)
	options.MaxConcurrentRequests = 2
	options.UsageImageStagingMaxBytes = int64(len(body))
	options.UsageArtifactMaxBytes = int64(len(body))
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	recorder := httptest.NewRecorder()
	writer := &blockingImageWriter{ResponseWriter: recorder, entered: make(chan struct{}), resume: make(chan struct{})}
	request := httptest.NewRequest(http.MethodGet, usageImagePath(), nil)
	request.Header.Set("Authorization", "Bearer "+testOperatorToken)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(writer, request)
	}()
	defer func() {
		select {
		case <-writer.resume:
		default:
			close(writer.resume)
		}
		<-done
	}()
	<-writer.entered
	entries, err := os.ReadDir(stagingDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging while sending: entries=%v err=%v", entries, err)
	}
	second := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if second.Code != http.StatusServiceUnavailable || second.Header().Get("Retry-After") != "1" || store.opens != 1 {
		t.Errorf("at capacity: status=%d retry-after=%q opens=%d", second.Code, second.Header().Get("Retry-After"), store.opens)
	}
	close(writer.resume)
	<-done
	if recorder.Code != http.StatusOK || !bytes.Equal(recorder.Body.Bytes(), body) {
		t.Fatalf("first response: status=%d body=%q", recorder.Code, recorder.Body.Bytes())
	}
	entries, err = os.ReadDir(stagingDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging after response: entries=%v err=%v", entries, err)
	}
	third := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if third.Code != http.StatusOK || store.opens != 2 {
		t.Fatalf("after release: status=%d opens=%d", third.Code, store.opens)
	}
}

type failingImageWriter struct{ http.ResponseWriter }

func (writer failingImageWriter) Write([]byte) (int, error) {
	return 0, errors.New("client disconnected")
}

func TestUsageImageStagingCleansUpAfterWriteFailure(t *testing.T) {
	stagingDir := t.TempDir()
	t.Setenv("TMP", stagingDir)
	t.Setenv("TMPDIR", stagingDir)
	body := testUsagePNG(t)
	options, _, store := usageImageOptions(body)
	options.UsageImageStagingMaxBytes = int64(len(body))
	options.UsageArtifactMaxBytes = int64(len(body))
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	request := httptest.NewRequest(http.MethodGet, usageImagePath(), nil)
	request.Header.Set("Authorization", "Bearer "+testOperatorToken)
	handler.ServeHTTP(failingImageWriter{httptest.NewRecorder()}, request)
	entries, err := os.ReadDir(stagingDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging after write failure: entries=%v err=%v", entries, err)
	}
	response := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if response.Code != http.StatusOK || store.opens != 2 {
		t.Fatalf("after write failure: status=%d opens=%d", response.Code, store.opens)
	}
}

func TestUsageImageStagingCleansUpAfterInvalidObject(t *testing.T) {
	stagingDir := t.TempDir()
	t.Setenv("TMP", stagingDir)
	t.Setenv("TMPDIR", stagingDir)
	body := testUsagePNG(t)
	options, _, store := usageImageOptions(body)
	options.UsageImageStagingMaxBytes = int64(len(body))
	options.UsageArtifactMaxBytes = int64(len(body))
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, options)
	store.openErr = errors.New("store unavailable")
	failed := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("open failure: status=%d", failed.Code)
	}
	store.openErr = nil
	store.readErr = errors.New("read interrupted")
	failed = performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("read failure: status=%d", failed.Code)
	}
	store.readErr = nil
	store.body = append(append([]byte(nil), body...), 'x')
	invalid := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if invalid.Code != http.StatusNotFound {
		t.Fatalf("extra byte: status=%d", invalid.Code)
	}
	entries, err := os.ReadDir(stagingDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging after rejection: entries=%v err=%v", entries, err)
	}
	store.body = body
	valid := performAuthorized(handler, http.MethodGet, usageImagePath(), nil)
	if valid.Code != http.StatusOK || !bytes.Equal(valid.Body.Bytes(), body) || store.opens != 4 {
		t.Fatalf("after rejection: status=%d opens=%d", valid.Code, store.opens)
	}
	entries, err = os.ReadDir(stagingDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging after response: entries=%v err=%v", entries, err)
	}
}
