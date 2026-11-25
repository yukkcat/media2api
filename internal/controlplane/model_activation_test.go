package controlplane

import (
	"context"
	"errors"
	"testing"
)

type activationStoreStub struct {
	request ModelRevisionActivation
	calls   int
}

func (store *activationStoreStub) ActivateModelRevision(_ context.Context, request ModelRevisionActivation) (PublicModelRecord, error) {
	store.calls++
	store.request = request
	return PublicModelRecord{ID: request.PublicModelID, ActiveRevisionID: &request.ModelRevisionID}, nil
}

func activationRequest() ModelRevisionActivation {
	previous := testModelConfigRevisionRaw
	return ModelRevisionActivation{
		TenantID: testModelConfigTenantRaw, PublicModelID: testModelConfigPublicRaw,
		ModelRevisionID: testModelConfigRevisionRaw, ExpectedActiveRevisionID: &previous,
		Actor: "operator", Reason: "verified image configuration",
	}
}

func TestModelActivationRejectsInvalidIdentityAndAuditBeforeStore(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		mutate func(*ModelRevisionActivation)
	}{
		{"tenant", func(r *ModelRevisionActivation) { r.TenantID = "" }},
		{"model", func(r *ModelRevisionActivation) { r.PublicModelID = "mr_" + r.PublicModelID }},
		{"revision", func(r *ModelRevisionActivation) { r.ModelRevisionID = "bad" }},
		{"expected revision", func(r *ModelRevisionActivation) { value := ""; r.ExpectedActiveRevisionID = &value }},
		{"missing actor", func(r *ModelRevisionActivation) { r.Actor = "" }},
		{"audit control character", func(r *ModelRevisionActivation) { r.Reason = "secret\nline" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &activationStoreStub{}
			manager, err := NewModelActivationManager(store)
			if err != nil {
				t.Fatal(err)
			}
			request := activationRequest()
			test.mutate(&request)
			if _, err := manager.ActivateModelRevision(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want invalid argument", err)
			}
			if store.calls != 0 {
				t.Fatal("invalid activation reached storage")
			}
		})
	}
}

func TestModelActivationPreservesCASExpectationAndCancellation(t *testing.T) {
	t.Parallel()
	store := &activationStoreStub{}
	manager, err := NewModelActivationManager(store)
	if err != nil {
		t.Fatal(err)
	}
	request := activationRequest()
	if _, err := manager.ActivateModelRevision(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if store.request.ExpectedActiveRevisionID == nil || *store.request.ExpectedActiveRevisionID != *request.ExpectedActiveRevisionID {
		t.Fatalf("CAS expectation = %v", store.request.ExpectedActiveRevisionID)
	}
	request.ExpectedActiveRevisionID = nil
	if _, err := manager.ActivateModelRevision(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if store.request.ExpectedActiveRevisionID != nil {
		t.Fatal("unset expectation was changed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.ActivateModelRevision(ctx, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if store.calls != 2 {
		t.Fatalf("calls = %d, canceled activation reached storage", store.calls)
	}
}
