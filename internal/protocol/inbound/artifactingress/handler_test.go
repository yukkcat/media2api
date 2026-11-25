package artifactingressin

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

func TestHandlerCreatesUploadsAndGetsIngressSession(t *testing.T) {
	t.Parallel()
	manager := &stubManager{session: testSession()}
	handler := newTestHandler(t, manager)

	create := httptest.NewRequest(http.MethodPost, "/v1/artifacts/ingress", strings.NewReader(`{"media_kind":"image","media_type":"image/png","encoding":"raw"}`))
	create.Header.Set("Authorization", "Bearer test-key")
	create.Header.Set("Idempotency-Key", "ingress-http-0001")
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, create)
	if created.Code != http.StatusCreated || created.Header().Get("Location") != "/v1/artifacts/ingress/"+manager.session.ID {
		t.Fatalf("create response = %d headers=%v body=%s", created.Code, created.Header(), created.Body.String())
	}
	if manager.create.IdempotencyScope != ingressIdempotencyScope || manager.create.Encoding != artifactingress.EncodingRaw || manager.create.MediaKind != media.KindImage {
		t.Fatalf("create command = %+v", manager.create)
	}

	upload := httptest.NewRequest(http.MethodPut, "/v1/artifacts/ingress/"+manager.session.ID+"/content", bytes.NewReader([]byte("streamed-image")))
	upload.Header.Set("Authorization", "Bearer test-key")
	uploadResponse := httptest.NewRecorder()
	handler.ServeHTTP(uploadResponse, upload)
	if uploadResponse.Code != http.StatusOK || string(manager.uploaded) != "streamed-image" {
		t.Fatalf("upload response = %d body=%s uploaded=%q", uploadResponse.Code, uploadResponse.Body.String(), manager.uploaded)
	}

	get := httptest.NewRequest(http.MethodGet, "/v1/artifacts/ingress/"+manager.session.ID, nil)
	get.Header.Set("Authorization", "Bearer test-key")
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get response = %d body=%s", getResponse.Code, getResponse.Body.String())
	}
}

func TestHandlerRequiresBearerAndIgnoresIdempotencyKey(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t, &stubManager{session: testSession()})

	missingBearer := httptest.NewRecorder()
	handler.ServeHTTP(missingBearer, httptest.NewRequest(http.MethodPost, "/v1/artifacts/ingress", nil))
	if missingBearer.Code != http.StatusUnauthorized {
		t.Fatalf("missing Bearer status = %d", missingBearer.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/artifacts/ingress", strings.NewReader(`{"media_kind":"image","media_type":"image/png","encoding":"raw"}`))
	request.Header.Set("Authorization", "Bearer test-key")
	request.Header.Add("Idempotency-Key", "malformed key !")
	request.Header.Add("Idempotency-Key", "second value")
	missingIdempotency := httptest.NewRecorder()
	handler.ServeHTTP(missingIdempotency, request)
	if missingIdempotency.Code != http.StatusCreated {
		t.Fatalf("request without idempotency key = %d %s", missingIdempotency.Code, missingIdempotency.Body.String())
	}
	if missingIdempotency.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("unexpected replay header: %v", missingIdempotency.Header())
	}
}

func TestHandlerRejectsOversizedCreateBodyBeforeManager(t *testing.T) {
	t.Parallel()
	manager := &stubManager{session: testSession()}
	handler := newTestHandler(t, manager, HandlerOptions{
		MaxConcurrentRequests: 1,
		MaxCreateBodyBytes:    64,
		MaxContentBodyBytes:   64,
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/artifacts/ingress", strings.NewReader(`{"media_kind":"`+strings.Repeat("x", 128)+`"}`))
	request.Header.Set("Authorization", "Bearer test-key")
	request.Header.Set("Idempotency-Key", "ingress-http-too-large")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if manager.create.IdempotencyKey != "" {
		t.Fatalf("oversized create reached manager: %+v", manager.create)
	}
}

func TestHandlerRejectsTrailingCreateBodyWhenLimitIsExceededOnSecondDecode(t *testing.T) {
	t.Parallel()
	manager := &stubManager{session: testSession()}
	valid := `{"media_kind":"image","media_type":"image/png","encoding":"raw"}`
	// Keep the first JSON object within the limit and force the second Decode
	// to encounter MaxBytesReader through a one-byte-at-a-time source.
	payload := valid + " " + strings.Repeat("x", 32)
	limit := int64(len(valid) + 1)
	handler := newTestHandler(t, manager, HandlerOptions{
		MaxConcurrentRequests: 1,
		MaxCreateBodyBytes:    limit,
		MaxContentBodyBytes:   limit,
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/artifacts/ingress", io.NopCloser(&oneByteReader{source: strings.NewReader(payload)}))
	request.Header.Set("Authorization", "Bearer test-key")
	request.Header.Set("Idempotency-Key", "ingress-http-trailing-too-large")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if manager.create.IdempotencyKey != "" {
		t.Fatalf("trailing oversized create reached manager: %+v", manager.create)
	}
}

func TestHandlerMapsOversizedUploadBodyToRequestTooLarge(t *testing.T) {
	t.Parallel()
	manager := &stubManager{session: testSession()}
	handler := newTestHandler(t, manager, HandlerOptions{
		MaxConcurrentRequests: 1,
		MaxCreateBodyBytes:    4,
		MaxContentBodyBytes:   8,
	})
	request := httptest.NewRequest(http.MethodPut, "/v1/artifacts/ingress/"+manager.session.ID+"/content", strings.NewReader("123456789"))
	request.Header.Set("Authorization", "Bearer test-key")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestHandlerReturnsDeclaredMediaTypeWhileSessionIsOpen(t *testing.T) {
	t.Parallel()
	session := testSession()
	session.MediaType = ""
	handler := newTestHandler(t, &stubManager{session: session})
	request := httptest.NewRequest(http.MethodGet, "/v1/artifacts/ingress/"+session.ID, nil)
	request.Header.Set("Authorization", "Bearer test-key")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"media_type":"image/png"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestHandlerMapsStableIngressFaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{err: artifactingress.ErrNotFound, status: http.StatusNotFound, code: "ingress_session_not_found"},
		{err: artifactingress.ErrExpired, status: http.StatusGone, code: "ingress_session_expired"},
		{err: &artifactingress.Fault{Kind: artifactingress.FaultTooLarge, Code: "input_too_large", Message: "too large"}, status: http.StatusRequestEntityTooLarge, code: "input_too_large"},
		{err: &artifactingress.Fault{Kind: artifactingress.FaultUnprocessable, Code: "invalid_image", Message: "invalid"}, status: http.StatusUnprocessableEntity, code: "invalid_image"},
		{err: artifactingress.ErrStateConflict, status: http.StatusConflict, code: "ingress_state_conflict"},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			manager := &stubManager{session: testSession(), getErr: test.err}
			handler := newTestHandler(t, manager)
			request := httptest.NewRequest(http.MethodGet, "/v1/artifacts/ingress/"+manager.session.ID, nil)
			request.Header.Set("Authorization", "Bearer test-key")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

type stubManager struct {
	session  artifactingress.Session
	create   artifactingress.CreateCommand
	uploaded []byte
	getErr   error
}

type oneByteReader struct {
	source io.Reader
}

func (reader *oneByteReader) Read(buffer []byte) (int, error) {
	if len(buffer) > 1 {
		buffer = buffer[:1]
	}
	return reader.source.Read(buffer)
}

func (manager *stubManager) CreateSession(_ context.Context, _ intake.AuthenticatedClient, command artifactingress.CreateCommand) (artifactingress.CreateResult, error) {
	manager.create = command
	return artifactingress.CreateResult{Session: manager.session}, nil
}

func (manager *stubManager) GetSession(context.Context, intake.AuthenticatedClient, string) (artifactingress.Session, error) {
	return manager.session, manager.getErr
}

func (manager *stubManager) Upload(_ context.Context, _ intake.AuthenticatedClient, command artifactingress.UploadCommand) (artifactingress.Session, error) {
	value, err := io.ReadAll(command.Body)
	manager.uploaded = value
	return manager.session, err
}

func newTestHandler(t *testing.T, manager artifactingress.Manager, options ...HandlerOptions) http.Handler {
	t.Helper()
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "test-key" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return testPrincipal(), nil
	})
	handler, err := NewHandler(manager, authenticator, slog.New(slog.NewTextHandler(io.Discard, nil)), options...)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	return handler
}

func testPrincipal() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_01K3KGR6A00000000000000000", ClientKeyID: "ck_01K3KGR6A00000000000000001",
	}
}

func testSession() artifactingress.Session {
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	return artifactingress.Session{
		ID: "ing_01K3KGR6A00000000000000002", TenantID: testPrincipal().TenantID, ClientKeyID: testPrincipal().ClientKeyID,
		ArtifactID: "art_01K3KGR6A00000000000000003", Status: artifactingress.StatusOpen,
		Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, DeclaredMediaType: "image/png",
		MediaType: "image/png", MaxBytes: 1024, ExpiresAt: now.Add(time.Hour), ArtifactExpiresAt: now.Add(24 * time.Hour),
	}
}
