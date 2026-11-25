package intake_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
)

func TestKeyProtocolPolicyNormalizesAndAuthorizesOneOrMany(t *testing.T) {
	input := []string{"OPENAI", "GEMINI", "OPENAI"}
	mode, allowed, err := intake.NormalizeProtocolPolicy("SELECTED", input)
	if err != nil || mode != "SELECTED" || !reflect.DeepEqual(allowed, []string{"GEMINI", "OPENAI"}) || input[0] != "OPENAI" {
		t.Fatalf("normalization: %s %v %v", mode, allowed, err)
	}
	for _, tt := range []struct {
		mode    string
		allowed []string
		valid   bool
	}{{"", nil, true}, {"ALL", nil, true}, {"ALL", []string{"OPENAI"}, false}, {"SELECTED", nil, false}, {"SELECTED", []string{"OPENAI"}, true}, {"SELECTED", []string{"bad name"}, false}, {"unknown", nil, false}} {
		_, _, err := intake.NormalizeProtocolPolicy(tt.mode, tt.allowed)
		if (err == nil) != tt.valid {
			t.Fatalf("invalid policy result: %+v %v", tt, err)
		}
	}
	client := intake.AuthenticatedClient{ProtocolMode: mode, AllowedProtocols: allowed}
	if !client.ProtocolAllowed("OPENAI") || !client.ProtocolAllowed("GEMINI") || client.ProtocolAllowed("GROK_IMAGES") {
		t.Fatal("wrong protocol grants")
	}
}

func TestRestrictedKeyCannotCreateOrReplayThroughAnotherFormat(t *testing.T) {
	module, repository, client := newFixture(t)
	cmd := validCommand("idem-protocol-policy", "cat")
	_, err := module.CreateJob(context.Background(), client, cmd)
	if err != nil {
		t.Fatal(err)
	}

	client.ProtocolMode = "SELECTED"
	client.AllowedProtocols = []string{"GEMINI"}
	for _, key := range []string{"idem-protocol-policy", "idem-protocol-new"} {
		cmd.SubmissionID = key
		_, err := module.CreateJob(context.Background(), client, cmd)
		fault, ok := intake.FaultFrom(err)
		if !ok || fault.Code != "client_protocol_forbidden" {
			t.Fatalf("unauthorized format accepted: %v", err)
		}
	}

	if repository.Stats().Jobs != 1 {
		t.Fatal("forbidden format created a Job")
	}
}

func TestCustomProtocolGrantsArePinnedToOneVersion(t *testing.T) {
	identity := intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, AdapterRevision: "custom-client/v1", TemplateRevision: "plugin-release-one"}
	client := intake.AuthenticatedClient{ProtocolMode: "SELECTED", AllowedProtocols: []string{identity.PermissionID()}}
	if !client.ProtocolIdentityAllowed(identity) {
		t.Fatal("exact version was denied")
	}
	next := identity
	next.TemplateRevision = "plugin-release-two"
	if client.ProtocolIdentityAllowed(next) {
		t.Fatal("grant leaked to another version")
	}
	for _, value := range []string{"CUSTOM_CLIENT", "CUSTOM_CLIENT:", "CUSTOM_CLIENT:../release", "CUSTOM_CLIENT:release/one"} {
		if _, _, err := intake.NormalizeProtocolPolicy("SELECTED", []string{value}); err == nil {
			t.Errorf("invalid grant accepted: %q", value)
		}
	}
	client.ProtocolMode, client.AllowedProtocols = "ALL", nil
	if !client.ProtocolIdentityAllowed(identity) || !client.ProtocolIdentityAllowed(next) {
		t.Fatal("ALL did not allow valid custom versions")
	}
	next.TemplateRevision = ""
	if client.ProtocolIdentityAllowed(next) {
		t.Fatal("ALL accepted an invalid identity")
	}
}

func TestCustomProtocolGrantRevocationBlocksCreationAndReplay(t *testing.T) {
	module, repository, client := newFixture(t)
	cmd := validCommand("idem-custom-policy", "cat")
	cmd.ClientProtocol = intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, AdapterRevision: "custom-client/v1", TemplateRevision: "plugin-release-one"}
	client.ProtocolMode, client.AllowedProtocols = "SELECTED", []string{cmd.ClientProtocol.PermissionID()}
	if _, err := module.CreateJob(context.Background(), client, cmd); err != nil {
		t.Fatal(err)
	}
	client.AllowedProtocols = []string{"CUSTOM_CLIENT:plugin-release-two"}
	for _, key := range []string{"idem-custom-policy", "idem-custom-new"} {
		cmd.SubmissionID = key
		_, err := module.CreateJob(context.Background(), client, cmd)
		if fault, ok := intake.FaultFrom(err); !ok || fault.Code != "client_protocol_forbidden" {
			t.Fatalf("revoked version accepted: %v", err)
		}
	}
	if repository.Stats().Jobs != 1 {
		t.Fatal("forbidden version created a Job")
	}
}
