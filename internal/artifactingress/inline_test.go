package artifactingress

import (
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestMaterializeInlineCreatesIndependentArtifacts(t *testing.T) {
	t.Parallel()
	module, repository, _ := newTestModule(t, 1<<20, nil)
	command := inlineCommand()
	content := modulePNG(t, 3, 2)
	first, err := MaterializeInline(context.Background(), module, testClient(), command, content)
	if err != nil || first.ArtifactID == "" {
		t.Fatalf("first materialization = %+v, error = %v", first, err)
	}
	recovered, err := MaterializeInline(context.Background(), module, testClient(), command, content)
	if err != nil || recovered.ArtifactID != first.ArtifactID {
		t.Fatalf("same internal submission did not recover its Artifact: first=%+v recovered=%+v err=%v", first, recovered, err)
	}
	secondCommand := command
	secondCommand.IdempotencyKey = "inline-input-job-2"
	replayed, err := MaterializeInline(context.Background(), module, testClient(), secondCommand, content)
	if err != nil || replayed.ArtifactID == "" || replayed.ArtifactID == first.ArtifactID {
		t.Fatalf("second materialization = %+v, error = %v; want a new Artifact", replayed, err)
	}
	thirdCommand := command
	thirdCommand.IdempotencyKey = "inline-input-job-3"
	changed, err := MaterializeInline(context.Background(), module, testClient(), thirdCommand, modulePNG(t, 2, 3))
	if err != nil || changed.ArtifactID == "" || changed.ArtifactID == first.ArtifactID || changed.ArtifactID == replayed.ArtifactID {
		t.Fatalf("changed materialization = %+v, error = %v; want a third Artifact", changed, err)
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.sessions) != 3 || repository.transitionCount != 9 {
		t.Fatalf("independent materialization count = sessions:%d transitions:%d, want 3/9", len(repository.sessions), repository.transitionCount)
	}
}

func TestMaterializeInlineKeepsProtocolScopesIndependent(t *testing.T) {
	t.Parallel()
	module, _, _ := newTestModule(t, 1<<20, nil)
	firstCommand := inlineCommand()
	secondCommand := firstCommand
	secondCommand.IdempotencyScope = "/v1beta/models:generateContent#inline-input-v1"
	first, err := MaterializeInline(context.Background(), module, testClient(), firstCommand, modulePNG(t, 3, 2))
	if err != nil {
		t.Fatal(err)
	}
	second, err := MaterializeInline(context.Background(), module, testClient(), secondCommand, modulePNG(t, 2, 3))
	if err != nil || second.ArtifactID == "" || second == first {
		t.Fatalf("second protocol materialization = %+v, error = %v; first = %+v", second, err, first)
	}
}

func TestMaterializeInlineRequiresReadyRawIngress(t *testing.T) {
	t.Parallel()
	_, err := MaterializeInline(context.Background(), nil, testClient(), inlineCommand(), []byte("image"))
	if fault, ok := FaultFrom(err); !ok || fault.Kind != FaultUnavailable {
		t.Fatalf("missing manager error = %v, want unavailable", err)
	}
	for _, encoding := range []Encoding{"", EncodingBase64} {
		manager := &inlineStubManager{}
		command := inlineCommand()
		command.Encoding = encoding
		_, err := MaterializeInline(context.Background(), manager, testClient(), command, []byte("image"))
		if fault, ok := FaultFrom(err); !ok || fault.Kind != FaultBadRequest || manager.createCalls != 0 {
			t.Fatalf("encoding %q error = %v, create calls = %d", encoding, err, manager.createCalls)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	manager := &inlineStubManager{}
	_, err = MaterializeInline(ctx, manager, testClient(), inlineCommand(), []byte("image"))
	if !errors.Is(err, context.Canceled) || manager.createCalls != 0 {
		t.Fatalf("canceled request error = %v, create calls = %d", err, manager.createCalls)
	}
}

func TestMaterializeInlinePreservesFailuresAndRequiresCompletion(t *testing.T) {
	t.Parallel()
	createErr := &Fault{Kind: FaultConflict, Code: "ingress_idempotency_conflict", Message: "conflict"}
	uploadErr := &Fault{Kind: FaultTooLarge, Code: "too_large", Message: "too large"}
	for _, test := range []struct {
		name        string
		manager     inlineStubManager
		wantErr     error
		uploadCalls int
	}{
		{name: "create failure", manager: inlineStubManager{createErr: createErr}, wantErr: createErr},
		{name: "upload failure", manager: inlineStubManager{uploadErr: uploadErr}, wantErr: uploadErr, uploadCalls: 1},
		{name: "expired upload", manager: inlineStubManager{uploadErr: ErrExpired}, wantErr: ErrExpired, uploadCalls: 1},
		{name: "upload canceled", manager: inlineStubManager{uploadErr: context.Canceled}, wantErr: context.Canceled, uploadCalls: 1},
		{name: "incomplete upload", manager: inlineStubManager{completed: Session{Status: StatusVerifying, ArtifactID: "art_pending"}}, wantErr: ErrStateConflict, uploadCalls: 1},
		{name: "missing Artifact", manager: inlineStubManager{completed: Session{Status: StatusCompleted}}, wantErr: ErrStateConflict, uploadCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := test.manager
			reference, err := MaterializeInline(context.Background(), &manager, testClient(), inlineCommand(), []byte("image"))
			if !errors.Is(err, test.wantErr) || reference.ArtifactID != "" || manager.uploadCalls != test.uploadCalls {
				t.Fatalf("reference = %+v, error = %v, uploads = %d; want error %v and uploads %d", reference, err, manager.uploadCalls, test.wantErr, test.uploadCalls)
			}
		})
	}
}

func inlineCommand() CreateCommand {
	return CreateCommand{
		IdempotencyScope: "/v1/jobs#inline-input-v1", IdempotencyKey: "inline-helper-0001",
		Encoding: EncodingRaw, MediaKind: media.KindImage, MediaType: "image/png",
	}
}

type inlineStubManager struct {
	createErr   error
	uploadErr   error
	completed   Session
	createCalls int
	uploadCalls int
}

func (manager *inlineStubManager) CreateSession(context.Context, intake.AuthenticatedClient, CreateCommand) (CreateResult, error) {
	manager.createCalls++
	return CreateResult{Session: Session{ID: "ingress_inline"}}, manager.createErr
}

func (manager *inlineStubManager) GetSession(context.Context, intake.AuthenticatedClient, string) (Session, error) {
	panic("inline materialization must use CreateSession and Upload")
}

func (manager *inlineStubManager) Upload(context.Context, intake.AuthenticatedClient, UploadCommand) (Session, error) {
	manager.uploadCalls++
	return manager.completed, manager.uploadErr
}
