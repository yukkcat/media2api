package controlplane

import (
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const (
	testModelConfigTenantRaw   = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testModelConfigPublicRaw   = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	testModelConfigRevisionRaw = "01ARZ3NDEKTSV4RRFFQ69G5FB1"
)

type modelConfigStoreStub struct {
	publicRequest   PublicModelCreate
	publicID        string
	publicResult    PublicModelRecord
	publicErr       error
	publicCalls     int
	revisionRequest ModelRevisionCreate
	revisionID      string
	revisionResult  ModelRevisionRecord
	revisionErr     error
	revisionCalls   int
}

func (stub *modelConfigStoreStub) CreatePublicModel(_ context.Context, request PublicModelCreate, id string) (PublicModelRecord, error) {
	stub.publicCalls++
	stub.publicRequest, stub.publicID = request, id
	if stub.publicErr != nil {
		return PublicModelRecord{}, stub.publicErr
	}
	return stub.publicResult, nil
}

func (stub *modelConfigStoreStub) CreateModelRevision(_ context.Context, request ModelRevisionCreate, id string) (ModelRevisionRecord, error) {
	stub.revisionCalls++
	stub.revisionRequest, stub.revisionID = request, id
	if stub.revisionErr != nil {
		return ModelRevisionRecord{}, stub.revisionErr
	}
	return stub.revisionResult, nil
}

func validModelRevisionCreate() ModelRevisionCreate {
	return ModelRevisionCreate{
		TenantID: testModelConfigTenantRaw, PublicModelID: testModelConfigPublicRaw,
		SchedulingDomainID: "img:000", Capabilities: intake.Capabilities{
			MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate}, MaxOutputs: 1,
		},

		PartialOutputPolicy: string(media.PartialRequireAll),
	}
}

func TestModelConfigManagerCreatesPublicModelWithNormalizedInput(t *testing.T) {
	t.Parallel()
	store := &modelConfigStoreStub{publicResult: PublicModelRecord{ID: testModelConfigPublicRaw, TenantID: testModelConfigTenantRaw, PublicID: "image-pro", Status: "ACTIVE"}}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"pm": "pm_" + testModelConfigPublicRaw}}
	manager, err := NewModelConfigManager(store, ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreatePublicModel(context.Background(), PublicModelCreate{TenantID: testModelConfigTenantRaw, PublicID: " image-pro "}); err != nil {
		t.Fatalf("CreatePublicModel() error = %v", err)
	}
	if store.publicCalls != 1 || store.publicID != testModelConfigPublicRaw || store.publicRequest.PublicID != "image-pro" || store.publicRequest.Status != "ACTIVE" {
		t.Fatalf("stored Public Model = %+v id=%q calls=%d", store.publicRequest, store.publicID, store.publicCalls)
	}
}

func TestModelConfigManagerValidatesPublicModelBeforeDependencies(t *testing.T) {
	t.Parallel()
	store := &modelConfigStoreStub{}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"pm": "pm_" + testModelConfigPublicRaw}}
	manager, err := NewModelConfigManager(store, ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []PublicModelCreate{
		{PublicID: "image-pro"},
		{TenantID: testModelConfigTenantRaw, PublicID: ""},
		{TenantID: testModelConfigTenantRaw, PublicID: "bad space"},
		{TenantID: testModelConfigTenantRaw, PublicID: "image-pro", Status: "PAUSED"},
	} {
		if _, err := manager.CreatePublicModel(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("request %+v error = %v, want ErrInvalidArgument", request, err)
		}
	}
	if store.publicCalls != 0 || len(ids.calls) != 0 {
		t.Fatalf("invalid requests reached dependencies: calls=%d ids=%v", store.publicCalls, ids.calls)
	}
}

func TestModelConfigManagerCreatesRevisionWithCanonicalValidationAndRawIDs(t *testing.T) {
	t.Parallel()
	store := &modelConfigStoreStub{revisionResult: ModelRevisionRecord{ID: testModelConfigRevisionRaw, TenantID: testModelConfigTenantRaw, PublicModelID: testModelConfigPublicRaw, Revision: 1, Status: "PUBLISHED"}}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"mr": "mr_" + testModelConfigRevisionRaw}}
	manager, err := NewModelConfigManager(store, ids)
	if err != nil {
		t.Fatal(err)
	}
	request := validModelRevisionCreate()
	if _, err := manager.CreateModelRevision(context.Background(), request); err != nil {
		t.Fatalf("CreateModelRevision() error = %v", err)
	}
	if store.revisionCalls != 1 || store.revisionID != testModelConfigRevisionRaw || store.revisionRequest.PublicModelID != testModelConfigPublicRaw || store.revisionRequest.Status != "PUBLISHED" {
		t.Fatalf("stored Model Revision = %+v id=%q calls=%d", store.revisionRequest, store.revisionID, store.revisionCalls)
	}
}

func TestModelConfigManagerRejectsInvalidRevisionBeforeStore(t *testing.T) {
	t.Parallel()
	store := &modelConfigStoreStub{}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"mr": "mr_" + testModelConfigRevisionRaw}}
	manager, err := NewModelConfigManager(store, ids)
	if err != nil {
		t.Fatal(err)
	}
	cases := []ModelRevisionCreate{
		{TenantID: testModelConfigTenantRaw, PublicModelID: testModelConfigPublicRaw, Status: "RETIRED"},
		func() ModelRevisionCreate {
			value := validModelRevisionCreate()
			value.PublicModelID = "pm_" + testModelConfigPublicRaw
			return value
		}(),
		func() ModelRevisionCreate {
			value := validModelRevisionCreate()
			value.PublicModelID = "invalid-model-id"
			return value
		}(),
		func() ModelRevisionCreate {
			value := validModelRevisionCreate()
			value.Capabilities.MaxOutputs = 0
			return value
		}(),
	}
	for _, request := range cases {
		if _, err := manager.CreateModelRevision(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("request %+v error = %v, want ErrInvalidArgument", request, err)
		}
	}
	if store.revisionCalls != 0 || len(ids.calls) != 0 {
		t.Fatalf("invalid revisions reached dependencies: calls=%d ids=%v", store.revisionCalls, ids.calls)
	}
}

func TestModelConfigManagerPropagatesStoreErrors(t *testing.T) {
	t.Parallel()
	store := &modelConfigStoreStub{publicErr: ErrPublicModelConflict, revisionErr: ErrModelRevisionConflict}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"pm": "pm_" + testModelConfigPublicRaw, "mr": "mr_" + testModelConfigRevisionRaw}}
	manager, err := NewModelConfigManager(store, ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreatePublicModel(context.Background(), PublicModelCreate{TenantID: testModelConfigTenantRaw, PublicID: "image-pro"}); !errors.Is(err, ErrPublicModelConflict) {
		t.Fatalf("Public Model error = %v", err)
	}
	if _, err := manager.CreateModelRevision(context.Background(), validModelRevisionCreate()); !errors.Is(err, ErrModelRevisionConflict) {
		t.Fatalf("Model Revision error = %v", err)
	}
}

var _ ModelConfigStore = (*modelConfigStoreStub)(nil)
