package controlplane

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/clientkey"
)

const (
	testClientKeyTenantRaw  = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testClientKeyAccountRaw = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	testClientKeyModelRaw   = "01ARZ3NDEKTSV4RRFFQ69G5FB1"
	testClientKeyIDRaw      = "01ARZ3NDEKTSV4RRFFQ69G5FB2"
)

type clientKeyConfigIDGeneratorStub struct{}

func (clientKeyConfigIDGeneratorStub) New(prefix string) (string, error) {
	if prefix != string(IDClientKey) {
		return "", errors.New("unexpected ID prefix")
	}
	return prefix + "_" + testClientKeyIDRaw, nil
}

type clientKeyConfigStoreStub struct {
	request       ClientKeyCreate
	id            string
	prefix        string
	secret        []byte
	modelIDs      []string
	result        ClientKeyRecord
	err           error
	callCount     int
	statusRequest ClientKeyStatusUpdate
	statusCalls   int
	deleteRequest ClientKeyDelete
	deleteCalls   int
	policyCalls   int
}

type clientKeySecretStoreStub struct {
	clientKeyConfigStoreStub
	envelope []byte
	version  string
}

func (stub *clientKeySecretStoreStub) CreateClientKeyWithSecret(ctx context.Context, request ClientKeyCreate, id, prefix string, secretHash, secretEnvelope []byte, secretKeyVersion string, modelIDs []string) (ClientKeyRecord, error) {
	stub.envelope = append([]byte(nil), secretEnvelope...)
	stub.version = secretKeyVersion
	return stub.CreateClientKey(ctx, request, id, prefix, secretHash, modelIDs)
}

func (stub *clientKeySecretStoreStub) GetClientKeySecret(_ context.Context, _, _ string) ([]byte, string, error) {
	return append([]byte(nil), stub.envelope...), stub.version, nil
}

func (stub *clientKeyConfigStoreStub) SetClientKeyPolicy(_ context.Context, _ ClientKeyPolicyUpdate) (ClientKeyRecord, error) {
	stub.policyCalls++
	return stub.result, stub.err
}

func (stub *clientKeyConfigStoreStub) SetClientKeyStatus(_ context.Context, request ClientKeyStatusUpdate) (ClientKeyRecord, error) {
	stub.statusRequest = request
	stub.statusCalls++
	return stub.result, stub.err
}

func (stub *clientKeyConfigStoreStub) DeleteClientKey(_ context.Context, request ClientKeyDelete) error {
	stub.deleteRequest = request
	stub.deleteCalls++
	return stub.err
}

func (stub *clientKeyConfigStoreStub) CreateClientKey(_ context.Context, request ClientKeyCreate, id, prefix string, secretHash []byte, modelIDs []string) (ClientKeyRecord, error) {
	stub.request, stub.id, stub.prefix = request, id, prefix
	stub.secret, stub.modelIDs = append([]byte(nil), secretHash...), append([]string(nil), modelIDs...)
	stub.callCount++
	if stub.err != nil {
		return ClientKeyRecord{}, stub.err
	}
	if stub.result.ID == "" {
		stub.result = ClientKeyRecord{ID: id, TenantID: request.TenantID, KeyPrefix: prefix, Status: request.Status, AllowedModels: append([]string(nil), modelIDs...)}
	}
	return stub.result, nil
}

func validClientKeyCreate() ClientKeyCreate {
	return ClientKeyCreate{
		TenantID: testClientKeyTenantRaw,

		AllowedPublicModelIDs: []string{"pm_" + testClientKeyModelRaw},
	}
}

func newClientKeyConfigManager(t *testing.T, store *clientKeyConfigStoreStub) *ClientKeyConfigManagerImpl {
	t.Helper()
	manager, err := NewClientKeyConfigManager(store, clientKeyConfigIDGeneratorStub{}, []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestClientKeyConfigManagerGeneratesOneTimeTokenAndStoresOnlyVerifier(t *testing.T) {
	t.Parallel()
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	request := validClientKeyCreate()
	request.AllowedPublicModelIDs = []string{"pm_" + testClientKeyModelRaw, testClientKeyModelRaw, "pm_" + testClientKeyModelRaw}
	created, err := manager.CreateClientKey(context.Background(), request)
	if err != nil {
		t.Fatalf("CreateClientKey() error = %v", err)
	}
	if created.Token == "" || store.callCount != 1 || store.id != testClientKeyIDRaw {
		t.Fatalf("created Client Key = %+v store=%+v", created, store)
	}
	prefix, err := clientkey.LookupPrefix(created.Token)
	if err != nil || prefix != store.prefix {
		t.Fatalf("token prefix = %q/%v, stored prefix = %q", prefix, err, store.prefix)
	}
	wantHash, err := clientkey.Hash([]byte("01234567890123456789012345678901"), created.Token)
	if err != nil || string(wantHash[:]) != string(store.secret) || len(store.secret) != sha256.Size {
		t.Fatalf("stored verifier does not authenticate token: err=%v len=%d", err, len(store.secret))
	}
	if len(store.modelIDs) != 1 || store.modelIDs[0] != testClientKeyModelRaw || len(created.Record.AllowedModels) != 1 {
		t.Fatalf("model grants were not normalized/deduplicated: %+v", store.modelIDs)
	}
}

func TestClientKeyConfigManagerRevealsPersistedToken(t *testing.T) {
	t.Parallel()
	store := &clientKeySecretStoreStub{}
	manager := newClientKeyConfigManager(t, &store.clientKeyConfigStoreStub)
	// Use the optional secret store seam explicitly: production PostgreSQL
	// persists the encrypted envelope, while lightweight stores may not.
	manager.store = store
	created, err := manager.CreateClientKey(context.Background(), validClientKeyCreate())
	if err != nil {
		t.Fatalf("CreateClientKey() error = %v", err)
	}
	request := ClientKeySecretRequest{TenantID: created.Record.TenantID, ClientKeyID: created.Record.ID}
	first, err := manager.RevealClientKey(context.Background(), request)
	if err != nil {
		t.Fatalf("first RevealClientKey() error = %v", err)
	}
	second, err := manager.RevealClientKey(context.Background(), request)
	if err != nil {
		t.Fatalf("second RevealClientKey() error = %v", err)
	}
	if first != created.Token || second != created.Token || first != second {
		t.Fatalf("revealed token changed: created=%q first=%q second=%q", created.Token, first, second)
	}
	if len(store.envelope) == 0 || store.version != clientKeySecretVersion {
		t.Fatalf("encrypted token envelope was not persisted: len=%d version=%q", len(store.envelope), store.version)
	}
}

func TestClientKeyConfigManagerAppliesDefaultsAndValidatesGrants(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*ClientKeyCreate)
	}{
		{name: "invalid model", mutate: func(request *ClientKeyCreate) { request.AllowedPublicModelIDs = []string{"pm_invalid"} }},
		{name: "invalid status", mutate: func(request *ClientKeyCreate) { request.Status = "PAUSED" }},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			store := &clientKeyConfigStoreStub{}
			manager := newClientKeyConfigManager(t, store)
			request := validClientKeyCreate()
			test.mutate(&request)
			if _, err := manager.CreateClientKey(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
			if store.callCount != 0 {
				t.Fatal("invalid request reached the store")
			}
		})
	}
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	created, err := manager.CreateClientKey(context.Background(), validClientKeyCreate())
	if err != nil || created.Record.Status != "ACTIVE" || store.request.Status != "ACTIVE" {
		t.Fatalf("defaults not applied: created=%+v request=%+v err=%v", created, store.request, err)
	}
}

func TestClientKeyConfigManagerPropagatesStoreError(t *testing.T) {
	t.Parallel()
	store := &clientKeyConfigStoreStub{err: ErrClientKeyConflict}
	manager := newClientKeyConfigManager(t, store)
	if _, err := manager.CreateClientKey(context.Background(), validClientKeyCreate()); !errors.Is(err, ErrClientKeyConflict) {
		t.Fatalf("error = %v, want ErrClientKeyConflict", err)
	}
}

var _ ClientKeyConfigStore = (*clientKeyConfigStoreStub)(nil)

func TestClientKeyGrantsRequirePublishedPluginVersions(t *testing.T) {
	published := catalogTestDescriptor("client", "my-images", "1.0.0")
	published.ClientPermission = "CUSTOM_CLIENT:plugin-one"
	retired := catalogTestDescriptor("client", "my-images", "0.9.0")
	retired.ClientPermission, retired.Manifest.Lifecycle = "CUSTOM_CLIENT:plugin-old", "retired"
	catalog, err := NewPluginCatalog([]PluginDescriptor{published, retired})
	if err != nil {
		t.Fatal(err)
	}
	for _, permission := range []string{published.ClientPermission, retired.ClientPermission, "CUSTOM_CLIENT:plugin-two", "CUSTOM_CLIENT"} {
		t.Run(permission, func(t *testing.T) {
			store := &clientKeyConfigStoreStub{}
			manager := newClientKeyConfigManager(t, store).WithPluginCatalog(catalog)
			request := validClientKeyCreate()
			request.ProtocolMode, request.AllowedProtocols = "SELECTED", []string{permission}
			_, createErr := manager.CreateClientKey(context.Background(), request)
			_, updateErr := manager.SetClientKeyPolicy(context.Background(), ClientKeyPolicyUpdate{
				TenantID: testClientKeyTenantRaw, ClientKeyID: testClientKeyIDRaw, ExpectedVersion: 1,
				ProtocolMode: "SELECTED", AllowedProtocols: []string{permission},
				AllowedPublicModelIDs: request.AllowedPublicModelIDs, Actor: "test", Reason: "update policy",
			})
			if permission == published.ClientPermission {
				if createErr != nil || updateErr != nil || store.callCount != 1 || store.policyCalls != 1 {
					t.Fatalf("published grant rejected: create=%v update=%v", createErr, updateErr)
				}
			} else if !errors.Is(createErr, ErrInvalidArgument) || !errors.Is(updateErr, ErrInvalidArgument) || store.callCount != 0 || store.policyCalls != 0 {
				t.Fatalf("unpublished grant reached persistence: create=%v update=%v", createErr, updateErr)
			}
		})
	}
}

func TestClientKeySelectedGrantsFailClosedWithoutCatalog(t *testing.T) {
	store := &clientKeyConfigStoreStub{}
	manager := newClientKeyConfigManager(t, store)
	request := validClientKeyCreate()
	request.ProtocolMode, request.AllowedProtocols = "SELECTED", []string{"OPENAI"}
	if _, err := manager.CreateClientKey(context.Background(), request); !errors.Is(err, ErrClientKeyConfigUnavailable) || store.callCount != 0 {
		t.Fatalf("missing catalog accepted a selected grant: %v", err)
	}
	request.ProtocolMode, request.AllowedProtocols = "ALL", nil
	if _, err := manager.CreateClientKey(context.Background(), request); err != nil || store.callCount != 1 {
		t.Fatalf("ALL unnecessarily depends on catalog: %v", err)
	}
}
