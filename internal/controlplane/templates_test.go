package controlplane

import (
	"context"
	"errors"
	"testing"

	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

const validProtocolTemplateJSON = `{
  "revision": " images/v1 ",
  "protocol": "custom",
  "capability": {
    "kinds": ["image"],
    "operations": {"generate": {"minimum_inputs": 0, "maximum_inputs": 1}}
  },
  "submit": {
    "method": "post",
    "path": "/images/{model}",
    "body": {"prompt": {"$ref": "request.prompt"}},
    "response": {"outputs": {"items_path": "data", "data_path": "b64_json", "encoding": "base64"}}
  }
}`

type protocolTemplateStoreStub struct {
	created      ProtocolTemplateValidation
	createActor  string
	createReason string
	updated      ProtocolTemplateValidation
	updateRev    string
	updateVer    int64
	updateActor  string
	updateReason string
	createCalls  int
	updateCalls  int
	publishCalls int
	retireCalls  int
}

func (stub *protocolTemplateStoreStub) CreateProtocolTemplateDraft(_ context.Context, value ProtocolTemplateValidation, actor, reason string) (ProtocolTemplateDraft, error) {
	stub.createCalls++
	stub.created, stub.createActor, stub.createReason = value, actor, reason
	return ProtocolTemplateDraft{Revision: value.Revision, Definition: value.Definition, Checksum: value.Checksum, Status: ProtocolTemplateDraftStatus, Version: 1}, nil
}

func (stub *protocolTemplateStoreStub) UpdateProtocolTemplateDraft(_ context.Context, revision string, value ProtocolTemplateValidation, version int64, actor, reason string) (ProtocolTemplateDraft, error) {
	stub.updateCalls++
	stub.updated, stub.updateRev, stub.updateVer = value, revision, version
	stub.updateActor, stub.updateReason = actor, reason
	return ProtocolTemplateDraft{Revision: revision, Definition: value.Definition, Checksum: value.Checksum, Status: ProtocolTemplateDraftStatus, Version: version + 1}, nil
}

func (stub *protocolTemplateStoreStub) PublishProtocolTemplateDraft(context.Context, string, string, string, int64) (ProtocolTemplateRevision, error) {
	stub.publishCalls++
	return ProtocolTemplateRevision{}, nil
}

func (stub *protocolTemplateStoreStub) RetireProtocolTemplate(context.Context, string, string, string) (ProtocolTemplateRevision, error) {
	stub.retireCalls++
	return ProtocolTemplateRevision{}, nil
}

func TestValidateProtocolTemplateNormalizesIdentityAndChecksum(t *testing.T) {
	t.Parallel()

	first, err := ValidateProtocolTemplate([]byte(validProtocolTemplateJSON))
	if err != nil {
		t.Fatalf("ValidateProtocolTemplate() error = %v", err)
	}
	second, err := ValidateProtocolTemplate([]byte(`{"submit":{"response":{"outputs":{"encoding":"base64","data_path":"b64_json","items_path":"data"}},"body":{"prompt":{"$ref":"request.prompt"}},"path":"/images/{model}","method":"POST"},"capability":{"operations":{"generate":{"maximum_inputs":1,"minimum_inputs":0}},"kinds":["image"]},"protocol":"CUSTOM","revision":"images/v1"}`))
	if err != nil {
		t.Fatalf("ValidateProtocolTemplate() reordered error = %v", err)
	}
	if first.Revision != "images/v1" || first.Protocol != "CUSTOM" || first.AdapterRevision != providertemplate.AdapterRevision {
		t.Fatalf("normalized identity = %+v", first)
	}
	if len(first.Definition) == 0 || len(first.Checksum) != 32 {
		t.Fatalf("normalized definition/checksum lengths = %d/%d", len(first.Definition), len(first.Checksum))
	}
	if string(first.Definition) != string(second.Definition) || string(first.Checksum) != string(second.Checksum) {
		t.Fatalf("equivalent definitions produced different canonical values\nfirst=%s\nsecond=%s", first.Definition, second.Definition)
	}
}

func TestValidateProtocolTemplateRejectsInvalidDefinitions(t *testing.T) {
	t.Parallel()

	for _, raw := range [][]byte{
		[]byte(`{}`),
		[]byte(`{"revision":"images/v1","protocol":"OPENAI"}`),
		[]byte(`{"revision":"images/v1","protocol":"CUSTOM","capability":{},"submit":{}}`),
		[]byte(`{"revision":"images/v1","protocol":"CUSTOM","capability":{"kinds":["image"],"operations":{"generate":{}}},"submit":{"method":"POST","path":"https://example.test","body":{},"response":{}}}`),
	} {
		if _, err := ValidateProtocolTemplate(raw); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ValidateProtocolTemplate(%s) error = %v, want ErrInvalidArgument", raw, err)
		}
	}
}

func TestProtocolTemplateManagerValidatesAndPassesCanonicalDrafts(t *testing.T) {
	t.Parallel()

	store := &protocolTemplateStoreStub{}
	manager, err := NewProtocolTemplateManager(store)
	if err != nil {
		t.Fatal(err)
	}
	created, err := manager.CreateDraft(context.Background(), CreateProtocolTemplateDraftRequest{
		Definition: []byte(validProtocolTemplateJSON), Actor: "operator-1", Reason: "initial import",
	})
	if err != nil {
		t.Fatalf("CreateDraft() error = %v", err)
	}
	if store.createCalls != 1 || created.Revision != "images/v1" || store.createActor != "operator-1" || store.createReason != "initial import" {
		t.Fatalf("create forwarding = calls=%d draft=%+v actor=%q reason=%q", store.createCalls, created, store.createActor, store.createReason)
	}
	updated, err := manager.UpdateDraft(context.Background(), UpdateProtocolTemplateDraftRequest{
		Revision: "images/v1", Definition: []byte(validProtocolTemplateJSON), ExpectedVersion: 1,
		Actor: "operator-2", Reason: "format cleanup",
	})
	if err != nil {
		t.Fatalf("UpdateDraft() error = %v", err)
	}
	if store.updateCalls != 1 || store.updateRev != "images/v1" || store.updateVer != 1 || updated.Version != 2 {
		t.Fatalf("update forwarding = calls=%d rev=%q version=%d draft=%+v", store.updateCalls, store.updateRev, store.updateVer, updated)
	}
}

func TestProtocolTemplateManagerRejectsMismatchedRevisionAndUnsafeAuditFields(t *testing.T) {
	t.Parallel()

	store := &protocolTemplateStoreStub{}
	manager, err := NewProtocolTemplateManager(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UpdateDraft(context.Background(), UpdateProtocolTemplateDraftRequest{
		Revision: "other/v1", Definition: []byte(validProtocolTemplateJSON), ExpectedVersion: 1, Actor: "operator", Reason: "ok",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("mismatched revision error = %v, want ErrInvalidArgument", err)
	}
	if store.updateCalls != 0 {
		t.Fatalf("mismatched revision reached store %d times", store.updateCalls)
	}
	invalid := []CreateProtocolTemplateDraftRequest{
		{Definition: []byte(validProtocolTemplateJSON), Actor: " operator", Reason: "ok"},
		{Definition: []byte(validProtocolTemplateJSON), Actor: "operator", Reason: " bad"},
		{Definition: []byte(validProtocolTemplateJSON), Actor: "operator\nadmin", Reason: "ok"},
	}
	for index, request := range invalid {
		if _, err := manager.CreateDraft(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid request %d error = %v, want ErrInvalidArgument", index, err)
		}
	}
	if _, err := manager.UpdateDraft(context.Background(), UpdateProtocolTemplateDraftRequest{
		Revision: "images/v1", Definition: []byte(validProtocolTemplateJSON), ExpectedVersion: 0, Actor: "operator", Reason: "ok",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("zero expected version error = %v, want ErrInvalidArgument", err)
	}
}

func TestNewProtocolTemplateManagerRequiresStore(t *testing.T) {
	t.Parallel()
	if _, err := NewProtocolTemplateManager(nil); err == nil {
		t.Fatal("NewProtocolTemplateManager(nil) accepted a nil store")
	}
}
