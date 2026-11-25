package controlplane

import (
	"errors"
	"testing"
)

func TestChannelSchedulingValidationAndDefaults(t *testing.T) {
	base := ChannelCreate{TenantID: testProviderConfigTenantRaw, Name: "channel", Protocol: "FAKE", MaxRemoteOperations: 32}
	value, err := normalizeChannelCreate(base)
	if err != nil || value.Priority != 0 || value.Weight != 1 {
		t.Fatalf("defaults=%+v err=%v", value, err)
	}
	for _, legacy := range []ChannelCreate{
		func() ChannelCreate { v := base; v.Priority = -1; return v }(),
		func() ChannelCreate { v := base; v.Priority = 1_000_001; return v }(),
		func() ChannelCreate { v := base; v.Weight = -1; return v }(),
		func() ChannelCreate { v := base; v.Weight = 1_000_001; return v }(),
	} {
		if _, err := normalizeChannelCreate(legacy); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("invalid scheduling fields should be rejected: %v", err)
		}
	}
	zero, weight := 0, 7
	patch := ChannelConfigUpdate{TenantID: testProviderConfigTenantRaw, ChannelID: testProviderConfigChannelRaw, ExpectedVersion: 1, Actor: "test", Priority: &zero, Weight: &weight}
	config, err := normalizeChannelConfigUpdate(patch)
	if err != nil || config.Priority == nil || *config.Priority != zero || config.Weight == nil || *config.Weight != weight {
		t.Fatalf("scheduling defaults should be accepted: value=%+v err=%v", config, err)
	}
}
