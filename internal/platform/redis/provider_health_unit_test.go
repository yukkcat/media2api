package redis

import (
	"errors"
	"testing"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/providerhealth"
)

func TestDecodeProviderHealthStateRejectsUnexpectedOrContradictoryFields(t *testing.T) {
	t.Parallel()
	target := providerhealth.ChannelTarget(ulid.Make().String(), ulid.Make().String())
	valid := map[string]string{
		"schema_version": "1", "last_sequence": "7", "consecutive_failures": "1",
		"cooldown_until_ms": "2000", "signal": "TRANSPORT", "updated_at_ms": "1000",
	}
	state, err := decodeProviderHealthState(target, valid)
	if err != nil || state.LastSequence != 7 || state.Signal != providerhealth.SignalTransport {
		t.Fatalf("decodeProviderHealthState() = %+v, error = %v", state, err)
	}
	for name, mutate := range map[string]func(map[string]string){
		"unexpected field":  func(fields map[string]string) { fields["unexpected"] = "value" },
		"bad sequence":      func(fields map[string]string) { fields["last_sequence"] = "zero" },
		"recovered cooling": func(fields map[string]string) { fields["signal"] = "RECOVERED" },
	} {
		t.Run(name, func(t *testing.T) {
			fields := make(map[string]string, len(valid))
			for key, value := range valid {
				fields[key] = value
			}
			mutate(fields)
			if _, err := decodeProviderHealthState(target, fields); !errors.Is(err, providerhealth.ErrProjectionCorrupt) {
				t.Fatalf("decode error = %v, want ErrProjectionCorrupt", err)
			}
		})
	}
}

func TestProviderHealthKeySeparatesChannelAndCredentialTargets(t *testing.T) {
	t.Parallel()
	tenant, channel, credential := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	channelKey := providerHealthKey(providerhealth.ChannelTarget(tenant, channel))
	credentialKey := providerHealthKey(providerhealth.CredentialTarget(tenant, channel, credential))
	if channelKey == credentialKey || channelKey == providerHealthEpochKey || credentialKey == providerHealthEpochKey {
		t.Fatalf("Provider Health keys collide: %q %q", channelKey, credentialKey)
	}
}
