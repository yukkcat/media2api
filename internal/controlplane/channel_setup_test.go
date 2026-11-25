package controlplane

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

type channelSetupStoreStub struct {
	providerConfigStoreStub
	calls int
}

func (store *channelSetupStoreStub) CreateChannelWithCredential(_ context.Context, channel ChannelCreate, channelID string, credential CredentialCreate, credentialID string, envelope []byte) (ChannelRecord, error) {
	store.calls++
	store.channelRequest, store.channelID = channel, channelID
	store.credentialRequest, store.credentialID, store.envelope = credential, credentialID, append([]byte(nil), envelope...)
	return store.channelResult, nil
}

func TestChannelSetupSealsBeforeAtomicWrite(t *testing.T) {
	for _, failure := range []string{"", "seal", "invalid", "unsupported"} {
		t.Run(failure, func(t *testing.T) {
			store := &channelSetupStoreStub{}
			var target ProviderConfigStore = store
			if failure == "unsupported" {
				target = &store.providerConfigStoreStub
			}
			ids := &providerConfigIDGeneratorStub{ids: map[string]string{"chn": "chn_" + testProviderConfigChannelRaw, "cred": "cred_" + testProviderConfigCredentialRaw}}
			sealer := &providerConfigSealerStub{result: []byte("encrypted-envelope")}
			if failure == "seal" {
				sealer.err = errors.New("unavailable")
			}
			manager, err := NewProviderConfigManager(target, ids, sealer, "v1")
			if err != nil {
				t.Fatal(err)
			}
			secret := []byte("write-only-key")
			initial := &InitialChannelCredential{Config: CredentialCreate{TenantID: "untrusted", ChannelID: "untrusted", Name: "primary", Weight: 1}, Secret: secret}
			if failure == "invalid" {
				initial.Config.Status = "INVALID"
			}
			_, err = manager.CreateChannel(context.Background(), ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "setup", Protocol: "OPENAI", MaxRemoteOperations: 10, InitialCredential: initial})
			if failure != "" {
				if err == nil || store.calls != 0 || store.channelCalls != 0 || store.credentialCalls != 0 {
					t.Fatalf("failed setup wrote configuration: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if store.calls != 1 || store.channelCalls != 0 || store.credentialCalls != 0 || store.channelRequest.InitialCredential != nil {
				t.Fatal("setup did not use a single sealed write")
			}
			if store.credentialRequest.TenantID != testProviderConfigTenantRaw || store.credentialRequest.ChannelID != testProviderConfigChannelRaw {
				t.Fatal("credential ownership was not bound by the manager")
			}
			if string(store.envelope) != "encrypted-envelope" || string(sealer.associatedData) != testProviderConfigTenantRaw+"\x00"+testProviderConfigChannelRaw+"\x00"+testProviderConfigCredentialRaw {
				t.Fatal("incorrect sealing scope")
			}
			if !bytes.Equal(secret, make([]byte, len(secret))) {
				t.Fatal("temporary plaintext retained")
			}
		})
	}
}
