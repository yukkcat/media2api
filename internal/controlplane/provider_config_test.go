package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	testProviderConfigTenantRaw     = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	testProviderConfigChannelRaw    = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	testProviderConfigCredentialRaw = "01ARZ3NDEKTSV4RRFFQ69G5FB1"
)

type providerConfigIDGeneratorStub struct {
	ids   map[string]string
	calls []string
}

func (stub *providerConfigIDGeneratorStub) New(prefix string) (string, error) {
	stub.calls = append(stub.calls, prefix)
	value, ok := stub.ids[prefix]
	if !ok {
		return "", errors.New("unexpected ID prefix")
	}
	return value, nil
}

type providerConfigSealerStub struct {
	version        string
	plaintext      []byte
	associatedData []byte
	result         []byte
	err            error
}

func (stub *providerConfigSealerStub) Seal(version string, plaintext, associatedData []byte) ([]byte, error) {
	stub.version = version
	stub.plaintext = append([]byte(nil), plaintext...)
	stub.associatedData = append([]byte(nil), associatedData...)
	if stub.err != nil {
		return nil, stub.err
	}
	return append([]byte(nil), stub.result...), nil
}

type providerConfigStoreStub struct {
	channelConfigRequest    ChannelConfigUpdate
	channelConfigCalls      int
	channelStatusRequest    ChannelStatusUpdate
	credentialStatusRequest CredentialStatusUpdate
	channelStatusCalls      int
	credentialStatusCalls   int
	channelRequest          ChannelCreate
	channelID               string
	credentialRequest       CredentialCreate
	credentialID            string
	envelope                []byte
	channelResult           ChannelRecord
	credentialResult        CredentialRecord
	channelErr              error
	credentialErr           error
	channelCalls            int
	credentialCalls         int
}

func (stub *providerConfigStoreStub) UpdateChannel(_ context.Context, request ChannelConfigUpdate) (ChannelRecord, error) {
	if err := request.ValidateAdapterBinding(stub.channelResult.Protocol); err != nil {
		return ChannelRecord{}, err
	}
	stub.channelConfigCalls++
	stub.channelConfigRequest = request
	return stub.channelResult, stub.channelErr
}

func (stub *providerConfigStoreStub) UpdateChannelStatus(_ context.Context, request ChannelStatusUpdate) (ChannelRecord, error) {
	stub.channelStatusCalls++
	stub.channelStatusRequest = request
	return stub.channelResult, stub.channelErr
}

func (stub *providerConfigStoreStub) UpdateCredentialStatus(_ context.Context, request CredentialStatusUpdate) (CredentialRecord, error) {
	stub.credentialStatusCalls++
	stub.credentialStatusRequest = request
	return stub.credentialResult, stub.credentialErr
}

func (stub *providerConfigStoreStub) CreateChannel(_ context.Context, request ChannelCreate, id string) (ChannelRecord, error) {
	stub.channelCalls++
	stub.channelRequest, stub.channelID = request, id
	if stub.channelErr != nil {
		return ChannelRecord{}, stub.channelErr
	}
	return stub.channelResult, nil
}

func (stub *providerConfigStoreStub) CreateCredential(_ context.Context, request CredentialCreate, id string, envelope []byte) (CredentialRecord, error) {
	stub.credentialCalls++
	stub.credentialRequest, stub.credentialID = request, id
	stub.envelope = append([]byte(nil), envelope...)
	if stub.credentialErr != nil {
		return CredentialRecord{}, stub.credentialErr
	}
	return stub.credentialResult, nil
}

func TestProviderConfigManagerCreatesChannelAfterStrictNormalization(t *testing.T) {
	t.Parallel()

	store := &providerConfigStoreStub{channelResult: ChannelRecord{ID: testProviderConfigChannelRaw, TenantID: testProviderConfigTenantRaw, Name: "OpenAI", Protocol: "OPENAI", Status: "ACTIVE", MaxRemoteOperations: 8}}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
	manager, err := NewProviderConfigManager(store, ids, nil, "v1")
	if err != nil {
		t.Fatal(err)
	}
	baseURL := " https://api.example.test/v1 "
	record, err := manager.CreateChannel(context.Background(), ChannelCreate{
		TenantID: testProviderConfigTenantRaw, Name: " OpenAI ", Protocol: "openai", BaseURL: &baseURL,
		Status: "", MaxRemoteOperations: 8,
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	if record.ID != testProviderConfigChannelRaw || store.channelCalls != 1 || store.channelID != testProviderConfigChannelRaw {
		t.Fatalf("created Channel = %+v, calls=%d id=%q", record, store.channelCalls, store.channelID)
	}
	if store.channelRequest.Name != "OpenAI" || store.channelRequest.Protocol != "OPENAI" || store.channelRequest.Status != "ACTIVE" || store.channelRequest.BaseURL == nil || *store.channelRequest.BaseURL != "https://api.example.test/v1" {
		t.Fatalf("normalized Channel request = %+v", store.channelRequest)
	}
}

func TestProviderConfigManagerValidatesChannelFieldsBeforeStore(t *testing.T) {
	t.Parallel()

	store := &providerConfigStoreStub{}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
	manager, err := NewProviderConfigManager(store, ids, nil, "v1")
	if err != nil {
		t.Fatal(err)
	}
	invalid := []ChannelCreate{
		{TenantID: "", Name: "name", Protocol: "OPENAI", MaxRemoteOperations: 1},
		{TenantID: testProviderConfigTenantRaw, Name: "", Protocol: "OPENAI", MaxRemoteOperations: 1},
		{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "UNSUPPORTED", MaxRemoteOperations: 1},
		{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", Status: "BROKEN", MaxRemoteOperations: 1},
		{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", MaxRemoteOperations: -1},
	}
	for index, request := range invalid {
		if _, err := manager.CreateChannel(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid Channel %d error = %v, want ErrInvalidArgument", index, err)
		}
	}
	badURL := "file:///tmp/provider"
	if _, err := manager.CreateChannel(context.Background(), ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", BaseURL: &badURL, MaxRemoteOperations: 1}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid URL error = %v, want ErrInvalidArgument", err)
	}
	if store.channelCalls != 0 {
		t.Fatalf("store calls = %d, want 0", store.channelCalls)
	}
}

func TestProviderConfigManagerRejectsChannelURLAndLimitBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		url    string
		mutate func(*ChannelCreate)
	}{
		{name: "name too long", mutate: func(request *ChannelCreate) { request.Name = strings.Repeat("x", 129) }},
		{name: "remote operations too high", mutate: func(request *ChannelCreate) { request.MaxRemoteOperations = 1_000_001 }},
		{name: "empty URL", url: " "},
		{name: "relative URL", url: "/v1/images"},
		{name: "missing host", url: "https://"},
		{name: "unsupported scheme", url: "ftp://provider.example/v1"},
		{name: "userinfo", url: "https://user:secret@provider.example/v1"},
		{name: "malformed URL", url: "https://provider.example/%zz"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := &providerConfigStoreStub{}
			ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
			manager, err := NewProviderConfigManager(store, ids, nil, "v1")
			if err != nil {
				t.Fatal(err)
			}
			request := ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", MaxRemoteOperations: 1}
			if test.url != "" || test.name == "empty URL" {
				request.BaseURL = &test.url
			}
			if test.mutate != nil {
				test.mutate(&request)
			}
			if _, err := manager.CreateChannel(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("CreateChannel() error = %v, want ErrInvalidArgument", err)
			}
			if store.channelCalls != 0 || len(ids.calls) != 0 {
				t.Fatalf("invalid Channel reached dependencies: calls=%d ids=%v", store.channelCalls, ids.calls)
			}
		})
	}
}

func TestProviderConfigManagerSealsCredentialWithIdentityAndNeverStoresPlaintext(t *testing.T) {
	t.Parallel()

	secret := []byte("provider-secret-value")
	envelope := []byte{0x01, 0x02, 0x03}
	sealer := &providerConfigSealerStub{result: envelope}
	store := &providerConfigStoreStub{credentialResult: CredentialRecord{ID: testProviderConfigCredentialRaw, TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", SecretConfigured: true, Status: "ACTIVE", Priority: 2, Weight: 3}}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"cred": "cred_" + testProviderConfigCredentialRaw}}
	manager, err := NewProviderConfigManager(store, ids, sealer, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreateCredential(context.Background(), CredentialCreate{
		TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: " primary ",
		Priority: 2, Weight: 3,
	}, secret); err != nil {
		t.Fatalf("CreateCredential() error = %v", err)
	}
	wantAAD := testProviderConfigTenantRaw + "\x00" + testProviderConfigChannelRaw + "\x00" + testProviderConfigCredentialRaw
	if sealer.version != "v1" || string(sealer.plaintext) != string(secret) || string(sealer.associatedData) != wantAAD {
		t.Fatalf("sealer inputs = version=%q plaintext=%q aad=%q", sealer.version, sealer.plaintext, sealer.associatedData)
	}
	if string(store.envelope) != string(envelope) || strings.Contains(string(store.envelope), string(secret)) {
		t.Fatalf("store envelope = %q, plaintext must not be persisted", store.envelope)
	}
	if store.credentialRequest.Name != "primary" || store.credentialRequest.KeyVersion != "v1" || store.credentialRequest.Priority != 0 || store.credentialRequest.Weight != 1 || store.credentialCalls != 1 {
		t.Fatalf("stored Credential request = %+v calls=%d", store.credentialRequest, store.credentialCalls)
	}
}

func TestProviderConfigManagerRejectsInvalidCredentialAndMissingSealer(t *testing.T) {
	t.Parallel()

	store := &providerConfigStoreStub{}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"cred": "cred_" + testProviderConfigCredentialRaw}}
	manager, err := NewProviderConfigManager(store, ids, nil, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreateCredential(context.Background(), CredentialCreate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1}, []byte("secret")); !errors.Is(err, ErrProviderConfigUnavailable) {
		t.Fatalf("missing sealer error = %v, want ErrProviderConfigUnavailable", err)
	}

	sealer := &providerConfigSealerStub{result: []byte("sealed")}
	manager, err = NewProviderConfigManager(store, ids, sealer, "v1")
	if err != nil {
		t.Fatal(err)
	}
	invalid := []CredentialCreate{
		{ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1},
		{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1, Status: "INVALID"},
	}
	for index, request := range invalid {
		if _, err := manager.CreateCredential(context.Background(), request, []byte("secret")); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("invalid Credential %d error = %v, want ErrInvalidArgument", index, err)
		}
	}
	if _, err := manager.CreateCredential(context.Background(), CredentialCreate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1}, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty secret error = %v, want ErrInvalidArgument", err)
	}
	if store.credentialCalls != 0 {
		t.Fatalf("store calls = %d, want 0", store.credentialCalls)
	}
}

func TestProviderConfigManagerValidatesAllCredentialBoundsBeforeSealing(t *testing.T) {
	t.Parallel()

	tooLargeSecret := make([]byte, 16<<20+1)
	tests := []struct {
		name   string
		mutate func(*CredentialCreate, *[]byte)
	}{
		{name: "name too long", mutate: func(request *CredentialCreate, _ *[]byte) { request.Name = strings.Repeat("x", 129) }},
		{name: "invalid status", mutate: func(request *CredentialCreate, _ *[]byte) { request.Status = "PAUSED" }},
		{name: "secret too large", mutate: func(_ *CredentialCreate, secret *[]byte) { *secret = tooLargeSecret }},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := &providerConfigStoreStub{}
			sealer := &providerConfigSealerStub{result: []byte("sealed")}
			ids := &providerConfigIDGeneratorStub{ids: map[string]string{"cred": "cred_" + testProviderConfigCredentialRaw}}
			manager, err := NewProviderConfigManager(store, ids, sealer, "v1")
			if err != nil {
				t.Fatal(err)
			}
			request := CredentialCreate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1}
			secret := []byte("secret")
			test.mutate(&request, &secret)
			if _, err := manager.CreateCredential(context.Background(), request, secret); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("CreateCredential() error = %v, want ErrInvalidArgument", err)
			}
			if store.credentialCalls != 0 || sealer.version != "" || len(ids.calls) != 0 {
				t.Fatalf("invalid Credential reached dependencies: store=%d sealerVersion=%q ids=%v", store.credentialCalls, sealer.version, ids.calls)
			}
		})
	}
}

func TestProviderConfigManagerDoesNotPersistOnSealingFailure(t *testing.T) {
	t.Parallel()

	store := &providerConfigStoreStub{}
	sealer := &providerConfigSealerStub{err: errors.New("keyring unavailable")}
	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"cred": "cred_" + testProviderConfigCredentialRaw}}
	manager, err := NewProviderConfigManager(store, ids, sealer, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreateCredential(context.Background(), CredentialCreate{
		TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1,
	}, []byte("secret")); err == nil || !strings.Contains(err.Error(), "seal Credential secret") {
		t.Fatalf("CreateCredential() error = %v, want sealing error", err)
	}
	if store.credentialCalls != 0 {
		t.Fatalf("store calls = %d, want 0", store.credentialCalls)
	}
}

func TestProviderConfigManagerRejectsMalformedGeneratedIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		prefix string
		value  string
		call   func(*ProviderConfigManager) error
	}{
		{name: "channel wrong prefix", prefix: "chn", value: "cred_" + testProviderConfigChannelRaw, call: func(manager *ProviderConfigManager) error {
			_, err := manager.CreateChannel(context.Background(), ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", MaxRemoteOperations: 1})
			return err
		}},
		{name: "credential malformed ULID", prefix: "cred", value: "cred_not-a-ulid", call: func(manager *ProviderConfigManager) error {
			_, err := manager.CreateCredential(context.Background(), CredentialCreate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Name: "primary", Weight: 1}, []byte("secret"))
			return err
		}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := &providerConfigStoreStub{}
			sealer := &providerConfigSealerStub{result: []byte("sealed")}
			manager, err := NewProviderConfigManager(store, &providerConfigIDGeneratorStub{ids: map[string]string{test.prefix: test.value}}, sealer, "v1")
			if err != nil {
				t.Fatal(err)
			}
			if err := test.call(manager); err == nil || !strings.Contains(err.Error(), "decode generated") {
				t.Fatalf("error = %v, want generated ID decode error", err)
			}
			if store.channelCalls != 0 || store.credentialCalls != 0 || sealer.version != "" {
				t.Fatalf("malformed ID reached persistence/sealer: channel=%d credential=%d sealerVersion=%q", store.channelCalls, store.credentialCalls, sealer.version)
			}
		})
	}
}

func TestProviderConfigManagerMapsStoreErrors(t *testing.T) {
	t.Parallel()

	ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw}}
	store := &providerConfigStoreStub{channelErr: ErrTenantNotFound}
	manager, err := NewProviderConfigManager(store, ids, nil, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreateChannel(context.Background(), ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "name", Protocol: "OPENAI", MaxRemoteOperations: 1}); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("store error = %v, want ErrTenantNotFound", err)
	}
}
