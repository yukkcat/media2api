package artifactingress

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"

	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	localstore "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestModuleUploadsRawAndBase64PNG(t *testing.T) {
	t.Parallel()
	content := modulePNG(t, 3, 2)
	for _, test := range []struct {
		name     string
		encoding Encoding
		body     []byte
	}{
		{name: "raw", encoding: EncodingRaw, body: content},
		{name: "base64", encoding: EncodingBase64, body: []byte(base64.StdEncoding.EncodeToString(content))},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			module, repository, store := newTestModule(t, 1<<20, nil)
			created := createTestSession(t, module, test.encoding, "ingress-module-"+test.name+"-0001", "image/png")
			completed, err := module.Upload(context.Background(), testClient(), UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(test.body),
			})
			if err != nil {
				t.Fatalf("Upload() error = %v", err)
			}
			if completed.Status != StatusCompleted || completed.SizeBytes != int64(len(content)) || completed.Width != 3 || completed.Height != 2 {
				t.Fatalf("completed Session = %+v", completed)
			}
			opened, err := store.Open(context.Background(), completed.ObjectKey)
			if err != nil {
				t.Fatalf("open published Artifact: %v", err)
			}
			published, _ := io.ReadAll(opened)
			_ = opened.Close()
			if !bytes.Equal(published, content) || repository.transitions() != 3 {
				t.Fatalf("published bytes/transitions differ: bytes=%d transitions=%d", len(published), repository.transitions())
			}
		})
	}
}

func TestModuleCompletedUploadReplayRequiresIdenticalContent(t *testing.T) {
	t.Parallel()
	content := modulePNG(t, 3, 2)
	different := modulePNG(t, 2, 3)
	for _, test := range []struct {
		name     string
		encoding Encoding
		encode   func([]byte) []byte
	}{
		{name: "raw", encoding: EncodingRaw, encode: func(value []byte) []byte { return value }},
		{name: "base64", encoding: EncodingBase64, encode: func(value []byte) []byte {
			return []byte(base64.StdEncoding.EncodeToString(value))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			module, repository, _ := newTestModule(t, 1<<20, nil)
			created := createTestSession(t, module, test.encoding, "ingress-completed-replay-"+test.name+"-0001", "image/png")
			completed, err := module.Upload(context.Background(), testClient(), UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(test.encode(content)),
			})
			if err != nil {
				t.Fatalf("initial Upload() error = %v", err)
			}

			replayed, err := module.Upload(context.Background(), testClient(), UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(test.encode(content)),
			})
			if err != nil || replayed != completed {
				t.Fatalf("identical replay = %+v, error = %v; want %+v", replayed, err, completed)
			}
			if repository.transitions() != 3 {
				t.Fatalf("identical replay changed state: transitions = %d", repository.transitions())
			}

			_, err = module.Upload(context.Background(), testClient(), UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(test.encode(different)),
			})
			fault, ok := FaultFrom(err)
			if !ok || fault.Kind != FaultConflict || fault.Code != "ingress_content_conflict" {
				t.Fatalf("different replay error = %#v, want content conflict", err)
			}
			current, loadErr := repository.GetSession(context.Background(), testClient(), created.Session.ID)
			if loadErr != nil || current != completed || repository.transitions() != 3 {
				t.Fatalf("different replay modified completed Session: current=%+v loadErr=%v transitions=%d", current, loadErr, repository.transitions())
			}
		})
	}
}

func TestModuleRejectsInvalidPayloadsAndMIME(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		encoding  Encoding
		mediaType string
		body      []byte
		maxBytes  int64
		faultKind FaultKind
		faultCode string
		wantText  string
	}{
		{name: "invalid base64", encoding: EncodingBase64, mediaType: "image/png", body: []byte("not!base64"), maxBytes: 1024, faultKind: FaultBadRequest, faultCode: "invalid_base64"},
		{name: "too large", encoding: EncodingRaw, mediaType: "image/png", body: modulePNG(t, 3, 2), maxBytes: 8, faultKind: FaultTooLarge, faultCode: "input_too_large"},
		{name: "mime mismatch", encoding: EncodingRaw, mediaType: "image/jpeg", body: modulePNG(t, 3, 2), maxBytes: 1024, faultKind: FaultUnprocessable, faultCode: "invalid_image", wantText: "不一致"},
		{name: "not image", encoding: EncodingRaw, mediaType: "image/png", body: []byte("plain text"), maxBytes: 1024, faultKind: FaultUnprocessable, faultCode: "invalid_image", wantText: "不受支持"},
		{name: "corrupted png", encoding: EncodingRaw, mediaType: "image/png", body: []byte("\x89PNG\r\n\x1a\nbroken"), maxBytes: 1024, faultKind: FaultUnprocessable, faultCode: "invalid_image", wantText: "损坏"},
		{name: "pixel limit", encoding: EncodingRaw, mediaType: "image/png", body: modulePNG(t, 40, 40), maxBytes: 65536, faultKind: FaultUnprocessable, faultCode: "invalid_image", wantText: "超出限制"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			module, _, _ := newTestModule(t, test.maxBytes, nil)
			created := createTestSession(t, module, test.encoding, "ingress-invalid-"+safeKey(test.name), test.mediaType)
			_, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(test.body)})
			fault, ok := FaultFrom(err)
			if !ok || fault.Kind != test.faultKind || fault.Code != test.faultCode {
				t.Fatalf("Upload() error = %#v, want %s/%s", err, test.faultKind, test.faultCode)
			}
			if test.wantText != "" && !bytes.Contains([]byte(fault.Message), []byte(test.wantText)) {
				t.Fatalf("fault.Message = %q, want substring %q", fault.Message, test.wantText)
			}
		})
	}
}

func TestModuleCreateAlwaysStartsANewSession(t *testing.T) {
	t.Parallel()
	module, _, _ := newTestModule(t, 1024, nil)
	create := CreateCommand{IdempotencyScope: "/v1/artifacts/ingress", Encoding: EncodingRaw, MediaKind: media.KindImage, MediaType: "image/png"}
	first, err := module.CreateSession(context.Background(), testClient(), create)
	if err != nil {
		t.Fatal(err)
	}
	second, err := module.CreateSession(context.Background(), testClient(), create)
	if err != nil {
		t.Fatal(err)
	}
	if second.Replayed || second.Session.ID == first.Session.ID || second.Session.ArtifactID == first.Session.ArtifactID {
		t.Fatalf("second session = %+v, first = %+v", second, first)
	}
	internal := create
	internal.IdempotencyKey = "inline-input-recovery-0001"
	third, err := module.CreateSession(context.Background(), testClient(), internal)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := module.CreateSession(context.Background(), testClient(), internal)
	if err != nil || !retried.Replayed || retried.Session.ID != third.Session.ID {
		t.Fatalf("internal retry = %+v, err=%v; want original session %+v", retried, err, third)
	}
	conflict := internal
	conflict.Encoding = EncodingBase64
	if _, err := module.CreateSession(context.Background(), testClient(), conflict); err == nil {
		t.Fatal("changed internal session parameters did not conflict")
	}
}

func TestModuleRecoversAfterPublishBeforeAvailableCommit(t *testing.T) {
	t.Parallel()
	repository := &memoryIngressRepository{failAvailableOnce: true}
	module, _, store := newTestModule(t, 1024, repository)
	content := modulePNG(t, 2, 2)
	created := createTestSession(t, module, EncodingRaw, "ingress-recover-publish-0001", "image/png")
	if _, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(content)}); err == nil {
		t.Fatal("first Upload() should fail after publish")
	}
	current, _ := repository.GetSession(context.Background(), testClient(), created.Session.ID)
	if current.Status != StatusVerifying {
		t.Fatalf("Session status after injected failure = %s", current.Status)
	}
	_ = store.Delete(context.Background(), current.StagingObjectKey)
	completed, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(content)})
	if err != nil || completed.Status != StatusCompleted {
		t.Fatalf("recovery Upload() = %+v, error = %v", completed, err)
	}
}

func TestModuleCancellationDoesNotPermanentlyFailSession(t *testing.T) {
	t.Parallel()
	store := &cancelAfterPutStore{objects: make(map[string][]byte)}
	module, repository, _ := newTestModule(t, 1024, nil, store)
	created := createTestSession(t, module, EncodingRaw, "ingress-cancel-0001", "image/png")
	ctx, cancel := context.WithCancel(context.Background())
	store.cancel = cancel
	_, err := module.Upload(ctx, testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(modulePNG(t, 2, 2))})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload() error = %v, want context.Canceled", err)
	}
	current, _ := repository.GetSession(context.Background(), testClient(), created.Session.ID)
	if current.Status != StatusReceiving || current.ArtifactStatus != artifact.ContentTransferring {
		t.Fatalf("canceled Session was made terminal: %+v", current)
	}
}

func TestModulePersistsExpiredSessionAndDoesNotExpireFailedSession(t *testing.T) {
	t.Parallel()
	module, repository, _ := newTestModule(t, 1024, nil)
	created := createTestSession(t, module, EncodingRaw, "ingress-expire-0001", "image/png")

	repository.mu.Lock()
	expired := repository.sessions[created.Session.ID]
	expired.ExpiresAt = expired.CreatedAt.Add(-time.Second)
	repository.sessions[created.Session.ID] = expired
	repository.mu.Unlock()

	if _, err := module.GetSession(context.Background(), testClient(), created.Session.ID); !errors.Is(err, ErrExpired) {
		t.Fatalf("GetSession() error = %v, want ErrExpired", err)
	}
	current, err := repository.GetSession(context.Background(), testClient(), created.Session.ID)
	if err != nil {
		t.Fatalf("load expired Session: %v", err)
	}
	if current.Status != StatusExpired || current.ArtifactStatus != artifact.ContentFailed || current.ErrorCode != "ingress_session_expired" {
		t.Fatalf("expired Session = %+v", current)
	}

	failed := &memoryIngressRepository{}
	failedModule, failedRepository, _ := newTestModule(t, 1024, failed)
	failedCreated := createTestSession(t, failedModule, EncodingRaw, "ingress-failed-not-expired-0001", "image/png")
	failedRepository.mu.Lock()
	value := failedRepository.sessions[failedCreated.Session.ID]
	value.Status = StatusFailed
	value.ArtifactStatus = artifact.ContentFailed
	value.ErrorCode = "invalid_image"
	value.ExpiresAt = value.CreatedAt.Add(-time.Second)
	failedRepository.sessions[failedCreated.Session.ID] = value
	failedRepository.mu.Unlock()
	loaded, err := failedModule.GetSession(context.Background(), testClient(), failedCreated.Session.ID)
	if err != nil || loaded.Status != StatusFailed {
		t.Fatalf("failed Session read = %+v, error = %v", loaded, err)
	}
}

type memoryIngressRepository struct {
	mu                sync.Mutex
	sessions          map[string]Session
	idempotency       map[string]string
	transitionCount   int
	failAvailableOnce bool
}

func (repository *memoryIngressRepository) CreateSession(_ context.Context, request CreateRequest) (CreateResult, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.initialize()
	key := request.Session.TenantID + "|" + request.Session.ClientKeyID + "|" + request.Session.IdempotencyScope + "|" + request.Session.IdempotencyKey
	if id, found := repository.idempotency[key]; found {
		stored := repository.sessions[id]
		if stored.Fingerprint != request.Session.Fingerprint || stored.FingerprintVersion != request.Session.FingerprintVersion {
			return CreateResult{}, &Fault{Kind: FaultConflict, Code: "ingress_idempotency_conflict", Message: "conflict"}
		}
		return CreateResult{Session: stored, Replayed: true}, nil
	}
	repository.sessions[request.Session.ID] = request.Session
	repository.idempotency[key] = request.Session.ID
	return CreateResult{Session: request.Session}, nil
}

func (repository *memoryIngressRepository) GetSession(_ context.Context, _ intake.AuthenticatedClient, id string) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.initialize()
	value, ok := repository.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	return value, nil
}

func (repository *memoryIngressRepository) BeginTransfer(_ context.Context, _ intake.AuthenticatedClient, id, _ string, now time.Time) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.initialize()
	value, ok := repository.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	if value.Status == StatusExpired || value.Expired(now.UTC()) {
		return Session{}, ErrExpired
	}
	if value.Status == StatusOpen {
		value.Status = StatusReceiving
		value.ArtifactStatus = artifact.ContentTransferring
		value.Version++
		value.ArtifactVersion++
		value.UpdatedAt = now.UTC()
		repository.sessions[id] = value
		repository.transitionCount++
	}
	return value, nil
}

func (repository *memoryIngressRepository) MarkExpired(_ context.Context, request MarkExpiredRequest) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.initialize()
	value, ok := repository.sessions[request.Session.ID]
	if !ok {
		return Session{}, ErrNotFound
	}
	if value.Status == StatusExpired || value.Status == StatusCompleted || value.Status == StatusFailed {
		return value, nil
	}
	if value.Version != request.Session.Version || value.ArtifactVersion != request.Session.ArtifactVersion || !value.Expired(request.Now.UTC()) {
		return Session{}, ErrStateConflict
	}
	value.Status = StatusExpired
	value.ArtifactStatus = artifact.ContentFailed
	value.ErrorCode = "ingress_session_expired"
	value.Version++
	value.ArtifactVersion++
	value.UpdatedAt = request.Now.UTC()
	repository.sessions[value.ID] = value
	repository.transitionCount++
	return value, nil
}

func (repository *memoryIngressRepository) MarkVerifying(_ context.Context, request MarkVerifyingRequest) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	value := repository.sessions[request.Session.ID]
	if value.Status != StatusReceiving || value.Version != request.Session.Version {
		return Session{}, ErrStateConflict
	}
	value.Status = StatusVerifying
	value.ArtifactStatus = artifact.ContentVerifying
	value.SizeBytes = request.Stored.SizeBytes
	value.ChecksumSHA256 = request.Stored.ChecksumSHA256
	value.Version++
	value.ArtifactVersion++
	value.UpdatedAt = request.Now.UTC()
	repository.sessions[value.ID] = value
	repository.transitionCount++
	return value, nil
}

func (repository *memoryIngressRepository) MarkAvailable(_ context.Context, request MarkAvailableRequest) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if repository.failAvailableOnce {
		repository.failAvailableOnce = false
		return Session{}, &Fault{Kind: FaultUnavailable, Code: "ingress_temporarily_unavailable", Message: "injected"}
	}
	value := repository.sessions[request.Session.ID]
	if value.Status == StatusCompleted {
		return value, nil
	}
	if value.Status != StatusVerifying || value.Version != request.Session.Version {
		return Session{}, ErrStateConflict
	}
	value.Status = StatusCompleted
	value.ArtifactStatus = artifact.ContentAvailable
	value.MediaType = request.Metadata.MediaType
	value.Width = request.Metadata.Width
	value.Height = request.Metadata.Height
	value.DurationMillis = request.Metadata.DurationMillis
	value.Version++
	value.ArtifactVersion++
	value.CompletedAt = request.Now.UTC()
	value.UpdatedAt = request.Now.UTC()
	repository.sessions[value.ID] = value
	repository.transitionCount++
	return value, nil
}

func (repository *memoryIngressRepository) MarkFailed(_ context.Context, request MarkFailedRequest) (Session, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	value := repository.sessions[request.Session.ID]
	if value.Status == StatusFailed {
		return value, nil
	}
	value.Status = StatusFailed
	value.ArtifactStatus = artifact.ContentFailed
	value.ErrorCode = request.Code
	value.Version++
	value.ArtifactVersion++
	value.UpdatedAt = request.Now.UTC()
	repository.sessions[value.ID] = value
	repository.transitionCount++
	return value, nil
}

func (repository *memoryIngressRepository) transitions() int {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.transitionCount
}

func (repository *memoryIngressRepository) initialize() {
	if repository.sessions == nil {
		repository.sessions = make(map[string]Session)
		repository.idempotency = make(map[string]string)
	}
}

func newTestModule(t *testing.T, maxBytes int64, supplied *memoryIngressRepository, suppliedStore ...artifact.StagingStore) (*Module, *memoryIngressRepository, artifact.StagingStore) {
	t.Helper()
	repository := supplied
	if repository == nil {
		repository = &memoryIngressRepository{}
	}
	var store artifact.StagingStore
	if len(suppliedStore) != 0 {
		store = suppliedStore[0]
	} else {
		var err error
		store, err = localstore.New(t.TempDir())
		if err != nil {
			t.Fatalf("local store: %v", err)
		}
	}
	validator, _ := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1000, MaxDimension: 100})
	clock := testkit.NewManualClock(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	module, err := NewModule(repository, store, validator, idgen.NewULIDGenerator(clock), clock, Config{
		StoreName: "local", RawMaxBytes: maxBytes, Base64MaxBytes: maxBytes,
		SessionTTL: time.Hour, ArtifactRetention: 24 * time.Hour, PersistenceTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module, repository, store
}

func createTestSession(t *testing.T, module *Module, encoding Encoding, key, mediaType string) CreateResult {
	t.Helper()
	result, err := module.CreateSession(context.Background(), testClient(), CreateCommand{
		IdempotencyScope: "/v1/artifacts/ingress", IdempotencyKey: key,
		Encoding: encoding, MediaKind: media.KindImage, MediaType: mediaType,
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	return result
}

func testClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_01K3KGR6A00000000000000000", ClientKeyID: "ck_01K3KGR6A00000000000000001",
	}
}

func modulePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	value := image.NewRGBA(image.Rect(0, 0, width, height))
	value.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, value); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buffer.Bytes()
}

func safeKey(value string) string {
	result := "ingress-invalid-"
	for _, current := range value {
		if current >= 'a' && current <= 'z' {
			result += string(current)
		} else {
			result += "-"
		}
	}
	return result + "-0001"
}

type cancelAfterPutStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	cancel  context.CancelFunc
}

func (store *cancelAfterPutStore) Put(_ context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	content, err := io.ReadAll(request.Body)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	object := artifact.StoredObject{Key: request.Key, SizeBytes: int64(len(content))}
	object.ChecksumSHA256 = [32]byte{1}
	store.mu.Lock()
	store.objects[request.Key] = content
	store.mu.Unlock()
	store.cancel()
	return object, nil
}

func (store *cancelAfterPutStore) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, artifact.ErrObjectNotFound
}

func (store *cancelAfterPutStore) Delete(context.Context, string) error { return nil }

func (store *cancelAfterPutStore) Publish(context.Context, artifact.StoredObject, string) (artifact.StoredObject, error) {
	return artifact.StoredObject{}, artifact.ErrObjectNotFound
}
