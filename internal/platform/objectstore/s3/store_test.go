package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/egress"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/yukkcat/media2api/internal/artifact"
)

func TestNormalizeEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		secure  bool
		want    string
		useTLS  bool
		wantErr bool
	}{
		{name: "host defaults to http", input: "minio:9000", want: "http://minio:9000"},
		{name: "host defaults to https", input: "objects.example", secure: true, want: "https://objects.example", useTLS: true},
		{name: "explicit scheme wins", input: "https://objects.example/", want: "https://objects.example", useTLS: true},
		{name: "reject path", input: "https://objects.example/base", wantErr: true},
		{name: "reject credentials", input: "https://user:secret@objects.example", wantErr: true},
		{name: "reject invalid scheme", input: "ftp://objects.example", wantErr: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, tls, err := normalizeEndpoint(test.input, test.secure)
			if test.wantErr {
				if err == nil {
					t.Fatalf("normalizeEndpoint() accepted %q", test.input)
				}
				return
			}
			if err != nil || got != test.want || tls != test.useTLS {
				t.Fatalf("normalizeEndpoint() = %q, %t, %v; want %q, %t", got, tls, err, test.want, test.useTLS)
			}
		})
	}
}

func TestNewValidatesConfigurationWithoutNetwork(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{}); err == nil {
		t.Fatal("New() accepted an empty configuration")
	}
	store, err := New(Config{
		Endpoint:  "http://127.0.0.1:9000",
		Bucket:    "media2api",
		AccessKey: "access",
		SecretKey: "secret",
		PathStyle: true,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if store.bucket != "media2api" || store.backend == nil {
		t.Fatalf("New() returned incomplete store: %+v", store)
	}
}

func TestMinioRequestsUseSharedOutboundProxy(t *testing.T) {
	t.Parallel()
	var proxyCalls int
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		proxyCalls++
		if request.URL.Scheme != "http" || request.URL.Host != "objects.example" || request.Method != http.MethodGet {
			t.Errorf("unexpected proxied S3 request: %s %s", request.Method, request.URL)
		}
		writer.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(writer, `<ListAllMyBucketsResult><Owner><ID>test</ID><DisplayName>test</DisplayName></Owner><Buckets></Buckets></ListAllMyBucketsResult>`)
	}))
	defer proxy.Close()
	store, err := New(Config{
		Endpoint:  "http://objects.example",
		Bucket:    "media2api",
		AccessKey: "access",
		SecretKey: "secret",
		Egress:    egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) { return proxy.URL, nil }}),
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := store.backend.(*minioBackend)
	if _, err := backend.client.ListBuckets(context.Background()); err != nil {
		t.Fatalf("ListBuckets() through shared proxy: %v", err)
	}
	if proxyCalls != 1 {
		t.Fatalf("proxy calls=%d, want 1", proxyCalls)
	}
}

func TestStorePutOpenDeleteAndIdempotency(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	store := &Store{bucket: "media2api", backend: backend}
	content := []byte("image bytes")
	wantChecksum := sha256.Sum256(content)
	stored, err := store.Put(context.Background(), artifact.PutRequest{Key: "staging/a", Body: bytes.NewReader(content), MaxBytes: 1024})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stored.SizeBytes != int64(len(content)) || stored.ChecksumSHA256 != wantChecksum {
		t.Fatalf("Put() result = %+v", stored)
	}
	replayed, err := store.Put(context.Background(), artifact.PutRequest{Key: stored.Key, Body: bytes.NewReader(content), MaxBytes: 1024})
	if err != nil || replayed != stored {
		t.Fatalf("idempotent Put() = %+v, %v", replayed, err)
	}
	reader, err := store.Open(context.Background(), stored.Key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	got, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("Open() bytes = %q, read=%v close=%v", got, readErr, closeErr)
	}
	if err := store.Delete(context.Background(), stored.Key); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if err := store.Delete(context.Background(), stored.Key); err != nil {
		t.Fatalf("idempotent Delete() error = %v", err)
	}
	if _, err := store.Open(context.Background(), stored.Key); !errors.Is(err, artifact.ErrObjectNotFound) {
		t.Fatalf("Open(deleted) error = %v, want not found", err)
	}
}

func TestStoreTestConnectionWritesReadsAndDeletesProbe(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	store := &Store{bucket: "media2api", backend: backend}
	if err := store.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.objects) != 0 {
		t.Fatalf("probe left objects behind: %v", backend.objects)
	}
}

func TestStoreRejectsConflictingBytesAndOversize(t *testing.T) {
	t.Parallel()
	store := &Store{bucket: "media2api", backend: newFakeBackend()}
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: "objects/a", Body: strings.NewReader("first"), MaxBytes: 64}); err != nil {
		t.Fatalf("first Put() error = %v", err)
	}
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: "objects/a", Body: strings.NewReader("second"), MaxBytes: 64}); !errors.Is(err, artifact.ErrObjectConflict) {
		t.Fatalf("conflicting Put() error = %v", err)
	}
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: "objects/large", Body: strings.NewReader("0123456789"), MaxBytes: 3}); !errors.Is(err, artifact.ErrObjectTooLarge) {
		t.Fatalf("oversize Put() error = %v", err)
	}
	if _, err := store.Open(context.Background(), "objects/large"); !errors.Is(err, artifact.ErrObjectNotFound) {
		t.Fatalf("oversize object lookup = %v", err)
	}
}

func TestStorePublishIsIdempotentAndConflictSafe(t *testing.T) {
	t.Parallel()
	backend := newFakeBackend()
	store := &Store{bucket: "media2api", backend: backend}
	staged, err := store.Put(context.Background(), artifact.PutRequest{Key: "staging/session", Body: strings.NewReader("verified"), MaxBytes: 64})
	if err != nil {
		t.Fatalf("staging Put() error = %v", err)
	}
	published, err := store.Publish(context.Background(), staged, "artifacts/result")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if published.Key != "artifacts/result" || published.SizeBytes != staged.SizeBytes || published.ChecksumSHA256 != staged.ChecksumSHA256 {
		t.Fatalf("published = %+v", published)
	}
	if replayed, err := store.Publish(context.Background(), staged, published.Key); err != nil || replayed != published {
		t.Fatalf("idempotent Publish() = %+v, %v", replayed, err)
	}
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: "artifacts/conflict", Body: strings.NewReader("other"), MaxBytes: 64}); err != nil {
		t.Fatalf("destination Put() error = %v", err)
	}
	if _, err := store.Publish(context.Background(), staged, "artifacts/conflict"); !errors.Is(err, artifact.ErrObjectConflict) {
		t.Fatalf("conflicting Publish() error = %v", err)
	}
	if err := store.Delete(context.Background(), staged.Key); err != nil {
		t.Fatalf("Delete(staging) error = %v", err)
	}
	if replayed, err := store.Publish(context.Background(), staged, published.Key); err != nil || replayed != published {
		t.Fatalf("Publish() after staging cleanup = %+v, %v", replayed, err)
	}
}

func TestStoreRejectsUnsafeKeysAndHonorsCancellation(t *testing.T) {
	t.Parallel()
	store := &Store{bucket: "media2api", backend: newFakeBackend()}
	for _, key := range []string{"", "/absolute", "../escape", "a/../escape", "a\\escape", "a//b", "./a"} {
		if _, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: strings.NewReader("x"), MaxBytes: 1}); err == nil {
			t.Errorf("Put(%q) unexpectedly succeeded", key)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Put(ctx, artifact.PutRequest{Key: "canceled/object", Body: strings.NewReader("x"), MaxBytes: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Put() error = %v", err)
	}
}

func TestStorePresignGetValidatesBoundsAndReturnsEphemeralProjection(t *testing.T) {
	t.Parallel()
	expiresAt := time.Date(2026, 9, 1, 12, 15, 0, 0, time.UTC)
	backend := &fakePresignBackend{
		fakeBackend: newFakeBackend(),
		projection: artifact.SignedURL{
			URL:       "https://cdn.example.test/object?X-Amz-Signature=redacted",
			ExpiresAt: expiresAt,
		},
	}
	store := &Store{bucket: "media2api", backend: backend}
	projection, err := store.PresignGet(context.Background(), "objects/result.png", time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	if projection != backend.projection || backend.key != "objects/result.png" || backend.ttl != time.Minute {
		t.Fatalf("PresignGet() = %#v, key=%q ttl=%s", projection, backend.key, backend.ttl)
	}
	for _, ttl := range []time.Duration{0, 999 * time.Millisecond, 7*24*time.Hour + time.Nanosecond} {
		if _, err := store.PresignGet(context.Background(), "objects/result.png", ttl); err == nil {
			t.Errorf("PresignGet(ttl=%s) unexpectedly succeeded", ttl)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.PresignGet(ctx, "objects/result.png", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("PresignGet(canceled) error = %v", err)
	}
}

func TestStorePresignGetFailsClosedForMissingSigner(t *testing.T) {
	t.Parallel()
	store := &Store{bucket: "media2api", backend: newFakeBackend()}
	if _, err := store.PresignGet(context.Background(), "objects/result.png", time.Minute); !errors.Is(err, artifact.ErrURLSigningUnavailable) {
		t.Fatalf("PresignGet() error = %v, want URL signing unavailable", err)
	}
}

func TestStorePresignGetUsesConfiguredPublicSigner(t *testing.T) {
	t.Parallel()
	private := &fakePresignBackend{fakeBackend: newFakeBackend(), projection: artifact.SignedURL{
		URL:       "http://minio:9000/media2api/private/object?X-Amz-Signature=private",
		ExpiresAt: time.Date(2026, 9, 1, 12, 15, 0, 0, time.UTC),
	}}
	public := &fakePresignBackend{fakeBackend: newFakeBackend(), projection: artifact.SignedURL{
		URL:       "https://cdn.example.test/media2api/private/object?X-Amz-Signature=public",
		ExpiresAt: time.Date(2026, 9, 1, 12, 15, 0, 0, time.UTC),
	}}
	store := &Store{bucket: "media2api", backend: private, signer: public}
	projection, err := store.PresignGet(context.Background(), "objects/result.png", time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	if projection.URL != public.projection.URL || public.key != "objects/result.png" || private.key != "" {
		t.Fatalf("PresignGet() = %#v, public=%q private=%q", projection, public.key, private.key)
	}
}

func TestMinioBackendUsesConditionalPutAndCopyHeaders(t *testing.T) {
	t.Parallel()
	transport := &captureTransport{}
	client, err := minio.New("http://objects.example", &minio.Options{
		Creds:        credentials.NewStaticV4("access", "secret", ""),
		Region:       "us-east-1",
		BucketLookup: minio.BucketLookupPath,
		Transport:    transport,
	})
	if err != nil {
		t.Fatalf("minio.New() error = %v", err)
	}
	backend := &minioBackend{client: client, core: &minio.Core{Client: client}, bucket: "media2api"}
	metadata := map[string]string{
		"media2api-sha256": "abc123",
		"media2api-size":   "11",
	}
	putResponse := httpResponse(http.StatusOK, "", nil)
	transport.response = putResponse
	defer func() { _ = putResponse.Body.Close() }()
	if err := backend.put(context.Background(), "staging/result", strings.NewReader("hello world"), 11, metadata, true); err != nil {
		t.Fatalf("backend.put() error = %v", err)
	}
	putRequest := transport.lastRequest()
	if putRequest.Method != http.MethodPut || putRequest.Header.Get("If-None-Match") != "*" ||
		putRequest.Header.Get("X-Amz-Meta-Media2api-Sha256") != "abc123" ||
		putRequest.Header.Get("X-Amz-Meta-Media2api-Size") != "11" {
		t.Fatalf("conditional PUT headers = %v", putRequest.Header)
	}

	copyResponse := httpResponse(http.StatusOK, `<CopyObjectResult><ETag>"etag"</ETag><LastModified>2026-09-01T00:00:00Z</LastModified></CopyObjectResult>`, nil)
	transport.response = copyResponse
	defer func() { _ = copyResponse.Body.Close() }()
	if err := backend.copy(context.Background(), "staging/result", "objects/result", metadata, true); err != nil {
		t.Fatalf("backend.copy() error = %v", err)
	}
	copyRequest := transport.lastRequest()
	if copyRequest.Method != http.MethodPut || copyRequest.Header.Get("If-None-Match") != "*" ||
		copyRequest.Header.Get("X-Amz-Copy-Source") != "media2api/staging/result" ||
		copyRequest.Header.Get("X-Amz-Meta-Media2api-Sha256") != "abc123" {
		t.Fatalf("conditional copy headers = %v", copyRequest.Header)
	}
}

type fakeBackend struct {
	mu      sync.Mutex
	objects map[string]fakeObject
}

type fakePresignBackend struct {
	*fakeBackend
	projection artifact.SignedURL
	key        string
	ttl        time.Duration
}

func (backend *fakePresignBackend) presignGet(_ context.Context, key string, ttl time.Duration) (artifact.SignedURL, error) {
	backend.key = key
	backend.ttl = ttl
	return backend.projection, nil
}

type captureTransport struct {
	request  *http.Request
	response *http.Response
}

func (transport *captureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.request = request.Clone(request.Context())
	if request.Body != nil {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		transport.request.Body = io.NopCloser(bytes.NewReader(body))
		request.Body = io.NopCloser(bytes.NewReader(body))
	}
	response := transport.response
	if response == nil {
		response = httpResponse(http.StatusOK, "", nil)
	}
	return response, nil
}

func (transport *captureTransport) lastRequest() *http.Request {
	if transport.request == nil {
		panic("capture transport did not receive a request")
	}
	return transport.request
}

func httpResponse(status int, body string, headers http.Header) *http.Response {
	if headers == nil {
		headers = make(http.Header)
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     headers,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

type fakeObject struct {
	bytes    []byte
	checksum [32]byte
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{objects: make(map[string]fakeObject)}
}

func (backend *fakeBackend) put(_ context.Context, key string, body io.Reader, size int64, metadata map[string]string, ifNoneMatch bool) error {
	content, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if int64(len(content)) != size {
		return fmt.Errorf("size mismatch")
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if _, exists := backend.objects[key]; exists && ifNoneMatch {
		return minio.ErrorResponse{Code: minio.PreconditionFailed, StatusCode: http.StatusPreconditionFailed}
	}
	checksum := sha256.Sum256(content)
	_ = metadata
	backend.objects[key] = fakeObject{bytes: append([]byte(nil), content...), checksum: checksum}
	return nil
}

func (backend *fakeBackend) open(_ context.Context, key string) (io.ReadCloser, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	object, ok := backend.objects[key]
	if !ok {
		return nil, artifact.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(object.bytes)), nil
}

func (backend *fakeBackend) stat(_ context.Context, key string) (objectInfo, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	object, ok := backend.objects[key]
	if !ok {
		return objectInfo{}, artifact.ErrObjectNotFound
	}
	return objectInfo{size: int64(len(object.bytes)), checksum: object.checksum, hasHash: true}, nil
}

func (backend *fakeBackend) delete(_ context.Context, key string) error {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	delete(backend.objects, key)
	return nil
}

func (backend *fakeBackend) copy(_ context.Context, source, destination string, _ map[string]string, ifNoneMatch bool) error {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	object, ok := backend.objects[source]
	if !ok {
		return artifact.ErrObjectNotFound
	}
	if _, exists := backend.objects[destination]; exists && ifNoneMatch {
		return minio.ErrorResponse{Code: minio.PreconditionFailed, StatusCode: http.StatusPreconditionFailed}
	}
	backend.objects[destination] = fakeObject{bytes: append([]byte(nil), object.bytes...), checksum: object.checksum}
	return nil
}

var _ backend = (*fakeBackend)(nil)
