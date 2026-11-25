package unifiedasyncin

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactingress"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

func TestUnifiedAsyncInlineInputsMaterializeBeforeIntakeAndCreateFreshArtifacts(t *testing.T) {
	t.Parallel()
	manager := newInlineIngressManager()
	creator := &recordingInlineCreator{}
	handler := newInlineHTTPHandler(t, creator, manager, HandlerOptions{
		MaxConcurrentRequests:  8,
		InputIngress:           manager,
		MaxInlineArtifactBytes: 1024,
		MaxInlineTotalBytes:    2048,
		MaxInlineInFlightBytes: 4096,
	})

	firstImage := base64.StdEncoding.EncodeToString([]byte("first-image"))
	mask := base64.StdEncoding.EncodeToString([]byte("mask-image"))
	body := fmt.Sprintf(`{
		"model":"image-pro",
		"media_kind":"image",
		"operation":"edit",
		"input":{
			"prompt":"edit it",
			"artifacts":[
				{"b64_json":%q,"media_type":"image/png"},
				{"artifact_id":"art_01ARZ3NDEKTSV4RRFFQ69G5FAV"}
			],
			"mask":{"b64_json":%q,"media_type":"image/png"}
		}
	}`, firstImage, mask)

	first := performInlineCreate(handler, "job-inline-0001", body)
	second := performInlineCreate(handler, "job-inline-0001", body)
	if first.Code != http.StatusAccepted || second.Code != http.StatusAccepted {
		t.Fatalf("create statuses = %d/%d; bodies=%s / %s", first.Code, second.Code, first.Body.String(), second.Body.String())
	}
	commands := creator.Commands()
	if len(commands) != 2 {
		t.Fatalf("Intake calls = %d, want 2", len(commands))
	}
	for index, command := range commands {
		if len(command.CanonicalRequest.Inputs) != 2 || command.CanonicalRequest.Mask == nil {
			t.Fatalf("command %d inputs = %+v mask=%+v", index, command.CanonicalRequest.Inputs, command.CanonicalRequest.Mask)
		}
		if command.CanonicalRequest.Inputs[1].ArtifactID != "art_01ARZ3NDEKTSV4RRFFQ69G5FAV" {
			t.Fatalf("command %d existing Artifact = %+v", index, command.CanonicalRequest.Inputs[1])
		}
	}
	if commands[0].CanonicalRequest.Inputs[0] == commands[1].CanonicalRequest.Inputs[0] ||
		*commands[0].CanonicalRequest.Mask == *commands[1].CanonicalRequest.Mask {
		t.Fatalf("fresh request reused materialized Artifact IDs: first=%+v second=%+v", commands[0].CanonicalRequest, commands[1].CanonicalRequest)
	}
	if commands[0].CanonicalRequest.Inputs[0].ArtifactID == commands[0].CanonicalRequest.Mask.ArtifactID {
		t.Fatal("image and mask positions shared one derived Artifact identity")
	}
	if got := manager.SessionCount(); got != 4 {
		t.Fatalf("Ingress Sessions = %d, want two images plus two masks", got)
	}
}

func TestUnifiedAsyncInlineChangedBytesCreateFreshRequest(t *testing.T) {
	t.Parallel()
	manager := newInlineIngressManager()
	creator := &recordingInlineCreator{}
	handler := newInlineHTTPHandler(t, creator, manager, HandlerOptions{
		MaxConcurrentRequests:  4,
		InputIngress:           manager,
		MaxInlineArtifactBytes: 1024,
		MaxInlineTotalBytes:    1024,
		MaxInlineInFlightBytes: 1024,
	})
	body := func(value string) string {
		return fmt.Sprintf(`{"model":"image-pro","media_kind":"image","operation":"edit","input":{"artifacts":[{"b64_json":%q,"media_type":"image/png"}]}}`, base64.StdEncoding.EncodeToString([]byte(value)))
	}
	if response := performInlineCreate(handler, "job-inline-conflict", body("first")); response.Code != http.StatusAccepted {
		t.Fatalf("first response = %d %s", response.Code, response.Body.String())
	}
	response := performInlineCreate(handler, "job-inline-conflict", body("different"))
	if response.Code != http.StatusAccepted {
		t.Fatalf("fresh request response = %d %s", response.Code, response.Body.String())
	}
	if got := len(creator.Commands()); got != 2 {
		t.Fatalf("changed request reached Intake %d times, want 2", got)
	}
}

func TestUnifiedAsyncInlineLimitsReturn413WithoutIngressOrIntake(t *testing.T) {
	t.Parallel()
	manager := newInlineIngressManager()
	creator := &recordingInlineCreator{}
	handler := newInlineHTTPHandler(t, creator, manager, HandlerOptions{
		MaxConcurrentRequests:  4,
		InputIngress:           manager,
		MaxInlineArtifactBytes: 3,
		MaxInlineTotalBytes:    6,
		MaxInlineInFlightBytes: 6,
	})
	body := fmt.Sprintf(`{"model":"image-pro","media_kind":"image","operation":"edit","input":{"artifacts":[{"b64_json":%q,"media_type":"image/png"}]}}`, base64.StdEncoding.EncodeToString([]byte("four")))
	response := performInlineCreate(handler, "job-inline-large", body)
	if response.Code != http.StatusRequestEntityTooLarge || !bytes.Contains(response.Body.Bytes(), []byte("inline_input_too_large")) {
		t.Fatalf("too-large response = %d %s", response.Code, response.Body.String())
	}
	if manager.SessionCount() != 0 || len(creator.Commands()) != 0 {
		t.Fatal("oversized inline input created an Ingress Session or reached Intake")
	}
}

func TestInputArtifactResolverRejectsURLBeforeAnyInlineSideEffect(t *testing.T) {
	t.Parallel()
	manager := newInlineIngressManager()
	resolver, err := newInputArtifactResolver(manager, 1024, 2048, 2048)
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.Resolve(context.Background(), inlinePrincipal(), "job-url-0001", []inputArtifactSource{
		inlineTestSource("inline", "input.artifacts.0", inputRoleImage, 0),
		{kind: inputArtifactURL, url: "https://example.com/image.png", param: "input.artifacts.1", role: inputRoleImage, position: 1},
	})
	if !errors.Is(err, errArtifactIngressUnavailable) {
		t.Fatalf("Resolve() error = %v", err)
	}
	if manager.SessionCount() != 0 {
		t.Fatal("URL rejection left a partially materialized inline Artifact")
	}
}

func TestInputArtifactResolverRejectsCapacityWithoutWaiting(t *testing.T) {
	t.Parallel()
	manager := newInlineIngressManager()
	manager.blockUpload = make(chan struct{})
	resolver, err := newInputArtifactResolver(manager, 8, 8, 8)
	if err != nil {
		t.Fatal(err)
	}
	source := []inputArtifactSource{inlineTestSource("12345678", "input.artifacts.0", inputRoleImage, 0)}
	firstDone := make(chan error, 1)
	go func() {
		_, resolveErr := resolver.Resolve(context.Background(), inlinePrincipal(), "job-capacity-1", source)
		firstDone <- resolveErr
	}()
	select {
	case <-manager.uploadEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("first resolver did not enter upload")
	}
	started := time.Now()
	_, secondErr := resolver.Resolve(context.Background(), inlinePrincipal(), "job-capacity-2", source)
	if time.Since(started) > 200*time.Millisecond {
		t.Fatal("capacity rejection waited instead of failing fast")
	}
	fault, ok := intake.FaultFrom(secondErr)
	if !ok || fault.Kind != intake.FaultUnavailable || fault.Code != "inline_input_capacity_exhausted" {
		t.Fatalf("second Resolve() error = %v", secondErr)
	}
	close(manager.blockUpload)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Resolve() error = %v", err)
	}
}

func inlineTestSource(value, param, role string, position int) inputArtifactSource {
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	return inputArtifactSource{
		kind: inputArtifactInline, inlineEncoded: encoded, inlineSize: int64(len(value)),
		mediaType: "image/png", param: param, role: role, position: position,
	}
}

type recordingInlineCreator struct {
	mu       sync.Mutex
	commands []intake.CreateCommand
}

func (creator *recordingInlineCreator) CreateJob(_ context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	creator.mu.Lock()
	creator.commands = append(creator.commands, command)
	index := len(creator.commands)
	creator.mu.Unlock()
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	return intake.CreateResult{Job: intake.JobSnapshot{
		ID: fmt.Sprintf("job_01ARZ3NDEKTSV4RRFFQ69G5F%02d", index), TenantID: client.TenantID,
		ClientKeyID: client.ClientKeyID, CanonicalRequest: command.CanonicalRequest,
		Status: job.StatusQueued, Version: 1, CreatedAt: now, UpdatedAt: now,
	}}, nil
}

func (creator *recordingInlineCreator) Commands() []intake.CreateCommand {
	creator.mu.Lock()
	defer creator.mu.Unlock()
	return append([]intake.CreateCommand(nil), creator.commands...)
}

type inlineController struct{}

func (inlineController) GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return jobcontrol.Job{}, jobcontrol.ErrNotFound
}

func (inlineController) ListArtifacts(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string, jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	return jobcontrol.ArtifactProjectionResult{}, jobcontrol.ErrNotFound
}

func (inlineController) CancelJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return jobcontrol.Job{}, jobcontrol.ErrNotFound
}

type inlineIngressManager struct {
	mu            sync.Mutex
	byKey         map[string]artifactingress.Session
	content       map[string][]byte
	next          int
	blockUpload   chan struct{}
	uploadEntered chan struct{}
	enteredOnce   atomic.Bool
}

func newInlineIngressManager() *inlineIngressManager {
	return &inlineIngressManager{
		byKey: make(map[string]artifactingress.Session), content: make(map[string][]byte),
		uploadEntered: make(chan struct{}, 1),
	}
}

func (manager *inlineIngressManager) CreateSession(_ context.Context, client intake.AuthenticatedClient, command artifactingress.CreateCommand) (artifactingress.CreateResult, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if session, found := manager.byKey[command.IdempotencyKey]; found {
		return artifactingress.CreateResult{Session: session, Replayed: true}, nil
	}
	manager.next++
	session := artifactingress.Session{
		ID: fmt.Sprintf("ing_%026d", manager.next), TenantID: client.TenantID, ClientKeyID: client.ClientKeyID,
		ArtifactID: fmt.Sprintf("art_%026d", manager.next), IdempotencyScope: command.IdempotencyScope,
		IdempotencyKey: command.IdempotencyKey, Status: artifactingress.StatusOpen,
		Encoding: command.Encoding, MediaKind: command.MediaKind, DeclaredMediaType: command.MediaType,
	}
	manager.byKey[command.IdempotencyKey] = session
	return artifactingress.CreateResult{Session: session}, nil
}

func (manager *inlineIngressManager) GetSession(_ context.Context, _ intake.AuthenticatedClient, sessionID string) (artifactingress.Session, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for _, session := range manager.byKey {
		if session.ID == sessionID {
			return session, nil
		}
	}
	return artifactingress.Session{}, artifactingress.ErrNotFound
}

func (manager *inlineIngressManager) Upload(ctx context.Context, _ intake.AuthenticatedClient, command artifactingress.UploadCommand) (artifactingress.Session, error) {
	payload, err := io.ReadAll(command.Body)
	if err != nil {
		return artifactingress.Session{}, err
	}
	if manager.blockUpload != nil && manager.enteredOnce.CompareAndSwap(false, true) {
		manager.uploadEntered <- struct{}{}
		select {
		case <-manager.blockUpload:
		case <-ctx.Done():
			return artifactingress.Session{}, ctx.Err()
		}
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for key, session := range manager.byKey {
		if session.ID != command.SessionID {
			continue
		}
		if existing, found := manager.content[session.ID]; found && !bytes.Equal(existing, payload) {
			return artifactingress.Session{}, &artifactingress.Fault{
				Kind: artifactingress.FaultConflict, Code: "ingress_content_conflict",
				Message: "Ingress Session already completed with different bytes",
			}
		}
		manager.content[session.ID] = append([]byte(nil), payload...)
		session.Status = artifactingress.StatusCompleted
		manager.byKey[key] = session
		return session, nil
	}
	return artifactingress.Session{}, artifactingress.ErrNotFound
}

func (manager *inlineIngressManager) SessionCount() int {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return len(manager.byKey)
}

func newInlineHTTPHandler(t *testing.T, creator intake.Creator, manager artifactingress.Manager, options HandlerOptions) http.Handler {
	t.Helper()
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "inline-test-key" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return inlinePrincipal(), nil
	})
	handler, err := NewHandler(creator, inlineController{}, authenticator, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	return handler
}

func performInlineCreate(handler http.Handler, idempotencyKey, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer inline-test-key")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func inlinePrincipal() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_01ARZ3NDEKTSV4RRFFQ69G5FAV", ClientKeyID: "ck_01ARZ3NDEKTSV4RRFFQ69G5FAW",
	}
}

var _ artifactingress.Manager = (*inlineIngressManager)(nil)
var _ intake.Creator = (*recordingInlineCreator)(nil)
var _ jobcontrol.Controller = inlineController{}
