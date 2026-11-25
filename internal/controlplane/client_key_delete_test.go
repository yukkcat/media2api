package controlplane

import (
	"context"
	"errors"
	"testing"
)

func TestClientKeyDeleteManagerValidatesAndNormalizesRequest(t *testing.T) {
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	request := ClientKeyDelete{
		TenantID: "ten_" + testClientKeyTenantRaw, ClientKeyID: "ck_" + testClientKeyIDRaw,
		ExpectedVersion: 7, Actor: "operator",
	}
	if err := manager.DeleteClientKey(context.Background(), request); err != nil {
		t.Fatalf("DeleteClientKey() error = %v", err)
	}
	if store.deleteCalls != 1 || store.deleteRequest.TenantID != testClientKeyTenantRaw || store.deleteRequest.ClientKeyID != testClientKeyIDRaw || store.deleteRequest.ExpectedVersion != 7 {
		t.Fatalf("stored delete request = %+v, calls = %d", store.deleteRequest, store.deleteCalls)
	}
}

func TestClientKeyDeleteManagerRejectsInvalidRequestsBeforePersistence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ClientKeyDelete)
	}{
		{name: "missing tenant", mutate: func(request *ClientKeyDelete) { request.TenantID = "" }},
		{name: "invalid tenant", mutate: func(request *ClientKeyDelete) { request.TenantID = "bad" }},
		{name: "invalid key", mutate: func(request *ClientKeyDelete) { request.ClientKeyID = "bad" }},
		{name: "zero version", mutate: func(request *ClientKeyDelete) { request.ExpectedVersion = 0 }},
		{name: "negative version", mutate: func(request *ClientKeyDelete) { request.ExpectedVersion = -1 }},
		{name: "invalid actor", mutate: func(request *ClientKeyDelete) { request.Actor = "operator\nadmin" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &clientKeyConfigStoreStub{}
			request := ClientKeyDelete{TenantID: testClientKeyTenantRaw, ClientKeyID: testClientKeyIDRaw, ExpectedVersion: 1, Actor: "operator"}
			test.mutate(&request)
			if err := newClientKeyConfigManager(t, store).DeleteClientKey(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("DeleteClientKey() error = %v, want invalid argument", err)
			}
			if store.deleteCalls != 0 {
				t.Fatalf("store called %d times for invalid request", store.deleteCalls)
			}
		})
	}
}

func TestClientKeyDeleteManagerCancellationAndUnavailable(t *testing.T) {
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := ClientKeyDelete{TenantID: testClientKeyTenantRaw, ClientKeyID: testClientKeyIDRaw, ExpectedVersion: 1, Actor: "operator"}
	if err := manager.DeleteClientKey(ctx, request); !errors.Is(err, context.Canceled) || store.deleteCalls != 0 {
		t.Fatalf("DeleteClientKey(cancelled) = %v, calls = %d", err, store.deleteCalls)
	}
	var missing *ClientKeyConfigManagerImpl
	if err := missing.DeleteClientKey(context.Background(), request); !errors.Is(err, ErrClientKeyConfigUnavailable) {
		t.Fatalf("missing manager DeleteClientKey() error = %v", err)
	}
	store.err = ErrClientKeyNotFound
	if err := manager.DeleteClientKey(context.Background(), request); !errors.Is(err, ErrClientKeyNotFound) {
		t.Fatalf("store error = %v, want not found", err)
	}
}
