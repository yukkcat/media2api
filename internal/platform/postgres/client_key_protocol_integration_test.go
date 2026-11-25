package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
)

func TestPostgresKeyProtocolPolicyVersionedAndLockedAtAcceptance(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repository, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := databaseID(f.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	var modelID string
	if err := f.pool.QueryRow(ctx, `SELECT public_model_id FROM client_key_model_grants WHERE tenant_id=$1 AND client_key_id=$2`, f.tenantID, keyID).Scan(&modelID); err != nil {
		t.Fatal(err)
	}
	update := controlplane.ClientKeyPolicyUpdate{TenantID: f.tenantID, ClientKeyID: keyID, ExpectedVersion: 1, AllowedPublicModelIDs: []string{modelID}, ProtocolMode: "SELECTED", AllowedProtocols: []string{"OPENAI"}, Actor: "protocol-test", Reason: "restrict format"}
	record, err := repository.SetClientKeyPolicy(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	if record.ConfigVersion != 2 || record.ProtocolMode != "SELECTED" || len(record.AllowedProtocols) != 1 {
		t.Fatalf("policy not persisted: %+v", record)
	}
	if _, err := repository.SetClientKeyPolicy(ctx, update); !errors.Is(err, controlplane.ErrClientKeyVersionConflict) {
		t.Fatalf("stale update accepted: %v", err)
	}
	update.ExpectedVersion = 2
	unchanged, err := repository.SetClientKeyPolicy(ctx, update)
	if err != nil || unchanged.ConfigVersion != 2 {
		t.Fatalf("no-op created a new version: %v", err)
	}
	var mode string
	var protocols []string
	var version int64
	if err := f.pool.QueryRow(ctx, `SELECT protocol_mode, allowed_protocols, config_version FROM client_keys WHERE tenant_id=$1 AND id=$2`, f.tenantID, keyID).Scan(&mode, &protocols, &version); err != nil {
		t.Fatal(err)
	}
	if mode != "SELECTED" || len(protocols) != 1 || protocols[0] != "OPENAI" || version != 2 {
		t.Fatalf("persisted policy = %s %v version=%d", mode, protocols, version)
	}
	// This principal predates the update (ALL). The locked row is authoritative.
	denied := integrationCommand("idem-format-revoked", "cat")
	if _, err := f.module.CreateJob(ctx, f.client, denied); err == nil {
		t.Fatal("stale principal bypassed locked policy")
	} else if fault, ok := intake.FaultFrom(err); !ok || fault.Code != "client_protocol_forbidden" {
		t.Fatalf("unexpected rejection: %v", err)
	}
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 0 {
		t.Fatal("forbidden format created a job")
	}
	auth, err := NewClientKeyAuthenticator(f.pool, f.pepper)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := auth.Authenticate(ctx, f.clientToken)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.ProtocolAllowed("OPENAI") || fresh.ProtocolAllowed("GEMINI") {
		t.Fatal("authenticator lost protocol policy")
	}
	allowed := integrationCommand("idem-format-allowed", "cat")
	allowed.ClientProtocol = intake.ClientProtocolIdentity{Protocol: "OPENAI", AdapterRevision: "openai-images-client/v1"}
	if _, err := f.module.CreateJob(ctx, fresh, allowed); err != nil {
		t.Fatalf("allowed format rejected: %v", err)
	}
	update.ProtocolMode = "ALL"
	update.AllowedProtocols = []string{}
	restored, err := repository.SetClientKeyPolicy(ctx, update)
	if err != nil || restored.ConfigVersion != 3 {
		t.Fatalf("restore all formats: %v", err)
	}
	if err := CheckIntakeSchema(ctx, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := CheckOperatorSchema(ctx, f.pool); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCustomPluginGrantIsRecheckedAtAcceptance(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	template := testClientRepositoryTemplate(t, "release-one")
	definition, err := template.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	manager := newClientTemplateRuntimeManager(t, f)
	if _, err := manager.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{Definition: definition, Actor: "protocol-test", Reason: "publish exact version"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{Revision: template.Revision(), Actor: "protocol-test", Reason: "publish exact version"}); err != nil {
		t.Fatal(err)
	}
	repository, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := databaseID(f.client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		t.Fatal(err)
	}
	var modelID string
	if err := f.pool.QueryRow(ctx, `SELECT public_model_id FROM client_key_model_grants WHERE tenant_id=$1 AND client_key_id=$2`, f.tenantID, keyID).Scan(&modelID); err != nil {
		t.Fatal(err)
	}
	identity := intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, AdapterRevision: "custom-client/v1", TemplateRevision: "release-one"}
	update := controlplane.ClientKeyPolicyUpdate{
		TenantID: f.tenantID, ClientKeyID: keyID, ExpectedVersion: 1, AllowedPublicModelIDs: []string{modelID},
		ProtocolMode: "SELECTED", AllowedProtocols: []string{identity.PermissionID()}, Actor: "protocol-test", Reason: "pin plugin version",
	}
	if _, err := repository.SetClientKeyPolicy(ctx, update); err != nil {
		t.Fatal(err)
	}
	command := integrationCommand("idem-custom-version", "cat")
	command.ClientProtocol = identity
	capture := &acceptanceCaptureRepository{Repository: f.repository}
	module, err := intake.NewModule(capture, idgen.NewULIDGenerator(f.clock), f.clock)
	if err != nil {
		t.Fatal(err)
	}
	created, err := module.CreateJob(ctx, f.client, command)
	if err != nil {
		t.Fatalf("exact custom version rejected: %v", err)
	}
	second, err := module.CreateJob(ctx, f.client, command)
	if err != nil {
		t.Fatalf("second authorized request failed: %v", err)
	}
	if created.Job.ID == second.Job.ID {
		t.Fatalf("same client key reused Job %q", created.Job.ID)
	}
	update.ExpectedVersion, update.AllowedProtocols = 2, []string{"CUSTOM_CLIENT:release-two"}
	if _, err := repository.SetClientKeyPolicy(ctx, update); err != nil {
		t.Fatal(err)
	}
	// The Intake transaction must recheck the current grant even when the
	// request was already decoded before the policy changed.
	if _, err := f.repository.CommitAcceptance(ctx, capture.Acceptance()); err == nil {
		t.Fatal("stale acceptance bypassed revoked grant")
	} else if fault, ok := intake.FaultFrom(err); !ok || fault.Code != "client_protocol_forbidden" {
		t.Fatalf("unexpected transactional replay rejection: %v", err)
	}
	// The cached principal still allows ALL. Each request must use the exact
	// grant on the locked database row, never the stale principal.
	for range 2 {
		_, err := f.module.CreateJob(ctx, f.client, command)
		if fault, ok := intake.FaultFrom(err); !ok || fault.Code != "client_protocol_forbidden" {
			t.Fatalf("revoked custom version bypassed locked policy: %v", err)
		}
	}
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("forbidden grant created a job: count=%d err=%v", count, err)
	}
}
