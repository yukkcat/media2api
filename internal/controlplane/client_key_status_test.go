package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func validClientKeyStatusUpdate() ClientKeyStatusUpdate {
	return ClientKeyStatusUpdate{TenantID: "ten_" + testClientKeyTenantRaw, ClientKeyID: "ck_" + testClientKeyIDRaw,
		Status: "DISABLED", ExpectedVersion: 7, Actor: "operator", Reason: "pause access"}
}

func TestClientKeyStatusManagerValidatesBeforePersistence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*ClientKeyStatusUpdate)
	}{
		{"missing tenant", func(r *ClientKeyStatusUpdate) { r.TenantID = "" }},
		{"wrong tenant prefix", func(r *ClientKeyStatusUpdate) { r.TenantID = "ck_" + testClientKeyTenantRaw }},
		{"invalid key", func(r *ClientKeyStatusUpdate) { r.ClientKeyID = "ck_invalid" }},
		{"missing status", func(r *ClientKeyStatusUpdate) { r.Status = "" }},
		{"invalid status", func(r *ClientKeyStatusUpdate) { r.Status = "REVOKED" }},
		{"untrimmed status", func(r *ClientKeyStatusUpdate) { r.Status = " ACTIVE" }},
		{"zero version", func(r *ClientKeyStatusUpdate) { r.ExpectedVersion = 0 }},
		{"negative version", func(r *ClientKeyStatusUpdate) { r.ExpectedVersion = -1 }},
		{"missing actor", func(r *ClientKeyStatusUpdate) { r.Actor = "" }},
		{"untrimmed actor", func(r *ClientKeyStatusUpdate) { r.Actor = " operator" }},
		{"actor control", func(r *ClientKeyStatusUpdate) { r.Actor = "operator\nadmin" }},
		{"actor byte limit", func(r *ClientKeyStatusUpdate) { r.Actor = strings.Repeat("中", 43) }},
		{"untrimmed reason", func(r *ClientKeyStatusUpdate) { r.Reason = "trailing " }},
		{"reason control", func(r *ClientKeyStatusUpdate) { r.Reason = "first\nsecond" }},
		{"reason byte limit", func(r *ClientKeyStatusUpdate) { r.Reason = strings.Repeat("中", 342) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &clientKeyConfigStoreStub{}
			manager := newClientKeyConfigManager(t, store)
			request := validClientKeyStatusUpdate()
			test.mutate(&request)
			if _, err := manager.SetClientKeyStatus(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
			if store.statusCalls != 0 || store.callCount != 0 {
				t.Fatal("invalid status request reached persistence")
			}
		})
	}
}

func TestClientKeyStatusManagerPreservesVersionAndDoesNotIssueSecret(t *testing.T) {
	t.Parallel()
	store := &clientKeyConfigStoreStub{result: ClientKeyRecord{ID: testClientKeyIDRaw, Status: "DISABLED", ConfigVersion: 8}}
	manager := newClientKeyConfigManager(t, store)
	request := validClientKeyStatusUpdate()
	request.Reason = ""
	result, err := manager.SetClientKeyStatus(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if store.statusRequest.TenantID != testClientKeyTenantRaw || store.statusRequest.ClientKeyID != testClientKeyIDRaw ||
		store.statusRequest.ExpectedVersion != 7 || store.statusRequest.Actor != "operator" || store.statusRequest.Reason != "" || result.ConfigVersion != 8 {
		t.Fatalf("incorrect status boundary: request=%+v result=%+v", store.statusRequest, result)
	}
	if store.statusCalls != 1 || store.callCount != 0 || len(store.secret) != 0 {
		t.Fatal("status update must not issue a token")
	}
	for _, want := range []error{ErrClientKeyNotFound, ErrClientKeyVersionConflict, ErrClientKeyConfigUnavailable} {
		store.err = want
		if _, err := manager.SetClientKeyStatus(context.Background(), request); !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
}

func TestClientKeyStatusManagerCancellationAndUnavailable(t *testing.T) {
	t.Parallel()
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.SetClientKeyStatus(ctx, validClientKeyStatusUpdate()); !errors.Is(err, context.Canceled) || store.statusCalls != 0 {
		t.Fatalf("canceled status update reached store: err=%v calls=%d", err, store.statusCalls)
	}
	var missing *ClientKeyConfigManagerImpl
	if _, err := missing.SetClientKeyStatus(context.Background(), validClientKeyStatusUpdate()); !errors.Is(err, ErrClientKeyConfigUnavailable) {
		t.Fatalf("error = %v, want unavailable", err)
	}
}
