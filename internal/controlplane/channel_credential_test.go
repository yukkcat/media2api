package controlplane

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

type channelCredentialStoreStub struct {
	providerConfigStoreStub
	change SealedChannelCredential
	calls  int
}

func (s *channelCredentialStoreStub) UpdateChannelWithCredential(_ context.Context, request ChannelConfigUpdate, change SealedChannelCredential) (ChannelRecord, error) {
	s.calls++
	s.channelConfigRequest, s.change = request, change
	return s.channelResult, nil
}

func TestChannelKeyChangeSealsAndClearsPlaintext(t *testing.T) {
	for _, scenario := range []string{"create", "replace", "seal failure", "missing version", "missing id", "empty secret"} {
		t.Run(scenario, func(t *testing.T) {
			store := &channelCredentialStoreStub{}
			ids := &providerConfigIDGeneratorStub{ids: map[string]string{"cred": "cred_" + testProviderConfigCredentialRaw}}
			sealer := &providerConfigSealerStub{result: []byte("encrypted-envelope")}
			manager, err := NewProviderConfigManager(store, ids, sealer, "v1")
			if err != nil {
				t.Fatal(err)
			}
			change := &ChannelCredentialChange{Secret: []byte("test-secret")}
			switch scenario {
			case "replace":
				change.ReplacesCredentialID, change.ExpectedVersion = "cred_"+testProviderConfigCredentialRaw, 3
			case "seal failure":
				sealer.err = errors.New("seal failed")
			case "missing version":
				change.ReplacesCredentialID = "cred_" + testProviderConfigCredentialRaw
			case "missing id":
				change.ExpectedVersion = 3
			case "empty secret":
				change.Secret = nil
			}
			_, err = manager.UpdateChannel(context.Background(), ChannelConfigUpdate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, Credential: change, ExpectedVersion: 1, Actor: "test"})
			if !bytes.Equal(change.Secret, make([]byte, len(change.Secret))) {
				t.Fatal("plaintext retained")
			}
			if scenario != "create" && scenario != "replace" {
				if err == nil || store.calls != 0 {
					t.Fatal("invalid change reached persistence")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if store.calls != 1 || store.channelConfigCalls != 0 || store.channelConfigRequest.Credential != nil {
				t.Fatal("expected one sealed atomic write")
			}
			if !bytes.Equal(store.change.Envelope, sealer.result) || store.change.ID != testProviderConfigCredentialRaw || store.change.KeyVersion != "v1" {
				t.Fatal("incorrect sealed change")
			}
			if string(sealer.associatedData) != testProviderConfigTenantRaw+"\x00"+testProviderConfigChannelRaw+"\x00"+testProviderConfigCredentialRaw {
				t.Fatal("wrong encryption scope")
			}
			if scenario == "replace" && (store.change.ReplacesCredentialID != testProviderConfigCredentialRaw || store.change.ExpectedVersion != 3) {
				t.Fatal("replacement comparison lost")
			}
		})
	}
}
