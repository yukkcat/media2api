package operatorhttp

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

func TestChannelPolicyErrorRulesRoundTrip(t *testing.T) {
	for _, raw := range []string{
		`{"expected_version":1,"errors":{"rules":[{"enabled":true,"upstream_status":"429","public_status":503,"public_message":"busy"}]}}`,
		`{"expected_version":1,"errors":{}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var body generated.SaveChannelPolicyJSONRequestBody
			if err := json.Unmarshal([]byte(raw), &body); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			var update controlplane.ChannelPolicyUpdate
			if err := json.Unmarshal(encoded, &update); err != nil {
				t.Fatal(err)
			}
			if err := update.Validate(); err != nil {
				t.Fatal(err)
			}
			dto, err := channelPolicyDTO(controlplane.ChannelPolicy{Version: 1, Policy: channelpolicy.Policy{Errors: *update.Errors}})
			if err != nil {
				t.Fatal(err)
			}
			var wantRules, gotRules int
			if body.Errors.Rules != nil {
				wantRules = len(*body.Errors.Rules)
			}
			if dto.Policy.Errors.Rules != nil {
				gotRules = len(*dto.Policy.Errors.Rules)
			}
			if wantRules != gotRules {
				t.Fatalf("error rules changed across the HTTP/domain DTO boundary: want %d, got %d", wantRules, gotRules)
			}
		})
	}
}
