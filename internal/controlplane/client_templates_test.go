package controlplane

import (
	"context"
	"errors"
	"testing"

	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

const validClientProtocolTemplateJSON = `{
  "revision": "images-v1",
  "mode": "async",
  "request": {
    "kind": "image",
    "operation": "generate",
    "model_path": "model",
    "prompt_path": "prompt"
  },
  "response": {
    "projection": "metadata",
    "accepted": {"id": {"$ref": "job.id"}},
    "pending": {"id": {"$ref": "job.id"}},
    "succeeded": {"id": {"$ref": "job.id"}},
    "failed": {"id": {"$ref": "job.id"}},
    "canceled": {"id": {"$ref": "job.id"}}
  }
}`

type clientProtocolTemplateStoreStub struct {
	created      ClientProtocolTemplateValidation
	createActor  string
	createReason string
	updated      ClientProtocolTemplateValidation
	updateRev    string
	updateVer    int64
	updateActor  string
	updateReason string
	createCalls  int
	updateCalls  int
	publishCalls int
	retireCalls  int
}

func (stub *clientProtocolTemplateStoreStub) CreateClientProtocolTemplateDraft(_ context.Context, value ClientProtocolTemplateValidation, actor, reason string) (ClientProtocolTemplateDraft, error) {
	stub.createCalls++
	stub.created, stub.createActor, stub.createReason = value, actor, reason
	return ClientProtocolTemplateDraft{
		Revision: value.Revision, Protocol: value.Protocol, AdapterRevision: value.AdapterRevision,
		Definition: value.Definition, Checksum: value.Checksum, Status: ClientProtocolTemplateDraftStatus, Version: 1,
	}, nil
}

func (stub *clientProtocolTemplateStoreStub) UpdateClientProtocolTemplateDraft(_ context.Context, revision string, value ClientProtocolTemplateValidation, version int64, actor, reason string) (ClientProtocolTemplateDraft, error) {
	stub.updateCalls++
	stub.updated, stub.updateRev, stub.updateVer = value, revision, version
	stub.updateActor, stub.updateReason = actor, reason
	return ClientProtocolTemplateDraft{
		Revision: revision, Protocol: value.Protocol, AdapterRevision: value.AdapterRevision,
		Definition: value.Definition, Checksum: value.Checksum, Status: ClientProtocolTemplateDraftStatus, Version: version + 1,
	}, nil
}

func (stub *clientProtocolTemplateStoreStub) PublishClientProtocolTemplateDraft(context.Context, string, string, string, int64) (ClientProtocolTemplateRevision, error) {
	stub.publishCalls++
	return ClientProtocolTemplateRevision{}, nil
}

func (stub *clientProtocolTemplateStoreStub) RetireClientProtocolTemplate(context.Context, string, string, string) (ClientProtocolTemplateRevision, error) {
	stub.retireCalls++
	return ClientProtocolTemplateRevision{}, nil
}

func TestValidateClientProtocolTemplateNormalizesIdentityAndChecksum(t *testing.T) {
	t.Parallel()

	first, err := ValidateClientProtocolTemplate([]byte(validClientProtocolTemplateJSON))
	if err != nil {
		t.Fatalf("ValidateClientProtocolTemplate() error = %v", err)
	}
	second, err := ValidateClientProtocolTemplate([]byte(`{"response":{"projection":"METADATA","canceled":{"id":{"$ref":"job.id"}},"failed":{"id":{"$ref":"job.id"}},"succeeded":{"id":{"$ref":"job.id"}},"pending":{"id":{"$ref":"job.id"}},"accepted":{"id":{"$ref":"job.id"}}},"request":{"prompt_path":"prompt","model_path":"model","operation":"GENERATE","kind":"IMAGE"},"mode":"ASYNC","revision":"images-v1"}`))
	if err != nil {
		t.Fatalf("reordered definition error = %v", err)
	}
	if first.Revision != "images-v1" || first.Protocol != customin.Protocol || first.AdapterRevision != customin.AdapterRevision {
		t.Fatalf("normalized identity = %+v", first)
	}
	if len(first.Definition) == 0 || len(first.Checksum) != 32 {
		t.Fatalf("normalized definition/checksum lengths = %d/%d", len(first.Definition), len(first.Checksum))
	}
	if string(first.Definition) != string(second.Definition) || string(first.Checksum) != string(second.Checksum) {
		t.Fatalf("equivalent definitions produced different canonical values\nfirst=%s\nsecond=%s", first.Definition, second.Definition)
	}
}

func TestValidateClientProtocolTemplateRejectsNonImageAndInvalidDefinitions(t *testing.T) {
	t.Parallel()

	for _, raw := range [][]byte{
		[]byte(`{}`),
		[]byte(`{"revision":"images-v1","mode":"async","request":{"kind":"video","operation":"generate","model_path":"model"},"response":{}}`),
		[]byte(`{"revision":"images-v1","mode":"async","request":{"kind":"image","operation":"generate","model_path":"model"},"response":{"accepted":{},"pending":{},"succeeded":{},"failed":{},"canceled":{},"unknown":{}}}`),
	} {
		if _, err := ValidateClientProtocolTemplate(raw); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ValidateClientProtocolTemplate(%s) error = %v, want ErrInvalidArgument", raw, err)
		}
	}
}

func TestClientProtocolTemplateManagerValidatesAndForwardsCanonicalDrafts(t *testing.T) {
	t.Parallel()

	store := &clientProtocolTemplateStoreStub{}
	manager, err := NewClientProtocolTemplateManager(store)
	if err != nil {
		t.Fatal(err)
	}
	created, err := manager.CreateDraft(context.Background(), CreateClientProtocolTemplateDraftRequest{
		Definition: []byte(validClientProtocolTemplateJSON), Actor: "operator-1", Reason: "initial import",
	})
	if err != nil {
		t.Fatalf("CreateDraft() error = %v", err)
	}
	if store.createCalls != 1 || created.Revision != "images-v1" || created.Protocol != customin.Protocol || store.createActor != "operator-1" || store.createReason != "initial import" {
		t.Fatalf("create forwarding = calls=%d draft=%+v actor=%q reason=%q", store.createCalls, created, store.createActor, store.createReason)
	}
	updated, err := manager.UpdateDraft(context.Background(), UpdateClientProtocolTemplateDraftRequest{
		Revision: "images-v1", Definition: []byte(validClientProtocolTemplateJSON), ExpectedVersion: 1,
		Actor: "operator-2", Reason: "format cleanup",
	})
	if err != nil {
		t.Fatalf("UpdateDraft() error = %v", err)
	}
	if store.updateCalls != 1 || store.updateRev != "images-v1" || store.updateVer != 1 || updated.Version != 2 {
		t.Fatalf("update forwarding = calls=%d rev=%q version=%d draft=%+v", store.updateCalls, store.updateRev, store.updateVer, updated)
	}
}

func TestClientProtocolTemplateManagerRejectsUnsafeRevisionAndAuditFields(t *testing.T) {
	t.Parallel()

	store := &clientProtocolTemplateStoreStub{}
	manager, err := NewClientProtocolTemplateManager(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UpdateDraft(context.Background(), UpdateClientProtocolTemplateDraftRequest{
		Revision: "images/v1", Definition: []byte(validClientProtocolTemplateJSON), ExpectedVersion: 1, Actor: "operator", Reason: "ok",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unsafe revision error = %v, want ErrInvalidArgument", err)
	}
	if _, err := manager.UpdateDraft(context.Background(), UpdateClientProtocolTemplateDraftRequest{
		Revision: "images-v1", Definition: []byte(validClientProtocolTemplateJSON), ExpectedVersion: 1, Actor: "operator", Reason: "ok",
	}); err != nil {
		t.Fatalf("valid UpdateDraft() error = %v", err)
	}
	for index, request := range []CreateClientProtocolTemplateDraftRequest{
		{Definition: []byte(validClientProtocolTemplateJSON), Actor: " operator", Reason: "ok"},
		{Definition: []byte(validClientProtocolTemplateJSON), Actor: "operator", Reason: " bad"},
		{Definition: []byte(validClientProtocolTemplateJSON), Actor: "operator\nadmin", Reason: "ok"},
	} {
		if _, err := manager.CreateDraft(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid request %d error = %v, want ErrInvalidArgument", index, err)
		}
	}
	if _, err := manager.Publish(context.Background(), PublishClientProtocolTemplateRequest{Revision: "images/v1", Actor: "operator", Reason: "ok"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unsafe Publish() revision error = %v", err)
	}
}

func TestNewClientProtocolTemplateManagerRequiresStore(t *testing.T) {
	t.Parallel()
	if _, err := NewClientProtocolTemplateManager(nil); err == nil {
		t.Fatal("NewClientProtocolTemplateManager(nil) accepted a nil store")
	}
}
