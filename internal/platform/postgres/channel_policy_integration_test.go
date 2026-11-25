package postgres

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestChannelPolicyAtomicPersistenceAndFrozenAttempt(t *testing.T) {
	base := newIntegrationFixture(t)
	seedOpenAICompositionRoute(t, base, "http://127.0.0.1:1") // Prepare only; no upstream I/O.
	ctx := t.Context()
	command := integrationCommand("channel-policy", "frozen policy")
	command.CanonicalRequest.ProviderOptions = nil
	command.CanonicalRequest.ImageSemantics = &media.ImageSemantics{Count: true, Formats: media.RasterFormats, Delivery: true}
	command.CanonicalRequest.Output.Width, command.CanonicalRequest.Output.Height = 1024, 1024
	if err := command.CanonicalRequest.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	created, err := base.module.CreateJob(ctx, base.client, command)
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := databaseID(created.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := NewExecutionRepository(base.pool, ExecutionRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	f := executionIntegrationFixture{integrationFixture: base, repository: repository, jobID: jobID, now: created.Job.UpdatedAt.Add(time.Minute)}
	f.work = latestExecutionWork(t, f)
	f.module = newArtifactIntegrationHarness(t, f, nil).module
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	var channel string
	if err := f.pool.QueryRow(ctx, `SELECT id FROM channels WHERE tenant_id=$1 AND protocol='OPENAI'`, f.tenantID).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	initial, err := repo.GetChannelPolicy(ctx, f.tenantID, channel)
	if err != nil {
		t.Fatal(err)
	}
	enabled, disabled := true, false
	mediaPolicy := channelpolicy.Media{ReferenceConversion: &enabled, ReferenceFormat: "BASE64", Delivery: "FORCE_URL", OutputFormat: "PNG", Storage: "LOCAL", OutputFormatMode: "LOCAL", ResponseFormatMode: "LOCAL"}
	requestPolicy := channelpolicy.Request{
		BodyEnabled: true, BodyOverrides: map[string]json.RawMessage{"quality": json.RawMessage(`"high"`)},
		HeadersEnabled: true, Headers: map[string]string{"X-Test": "value"},
	}
	errorPolicy := channelpolicy.Errors{Rules: []channelpolicy.ErrorRule{{
		Enabled: true, UpstreamStatus: "429", PublicStatus: 503, PublicMessage: "Upstream busy",
	}}}
	imageRules := []media.ImageRule{{Action: "set", Path: "output.geometry", Value: json.RawMessage(`{"mode":"constrained","pixels":{"width":512,"height":512}}`)}}
	responseRules := provider.ResponseRules{Mode: "custom", SuccessCodes: "200-299,500", FailureCodes: "400-499,501-599"}
	update := controlplane.ChannelPolicyUpdate{
		TenantID: f.tenantID, ChannelID: channel, ExpectedVersion: initial.Version,
		Media: &mediaPolicy, Request: &requestPolicy, Errors: &errorPolicy,
		ImageRules: &imageRules, ExpectedImageRulesVersion: &initial.ImageRules.Version,
		ResponseRules: &responseRules, ExpectedResponseRulesVersion: &initial.ResponseRules.Version,
	}
	saved, err := repo.SaveChannelPolicy(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	wantPolicy := channelpolicy.Policy{Media: mediaPolicy, Request: requestPolicy, Errors: errorPolicy}
	if saved.Version != initial.Version+1 || saved.ImageRules.Version != initial.ImageRules.Version+1 || saved.ResponseRules.Version != initial.ResponseRules.Version+1 ||
		!reflect.DeepEqual(saved.Policy, wantPolicy) || !jsonEqual(saved.ImageRules.Rules, imageRules) || saved.ResponseRules.Rules != responseRules {
		t.Fatalf("composite save: %+v", saved)
	}
	update.ExpectedVersion = saved.Version
	update.ExpectedImageRulesVersion = &saved.ImageRules.Version
	update.ExpectedResponseRulesVersion = &saved.ResponseRules.Version
	unchanged, err := repo.SaveChannelPolicy(ctx, update)
	if err != nil || !reflect.DeepEqual(unchanged, saved) {
		t.Fatalf("no-op changed policy or rule versions: %+v %v", unchanged, err)
	}
	assertUnchanged := func() {
		t.Helper()
		current, err := repo.GetChannelPolicy(ctx, f.tenantID, channel)
		if err != nil || !reflect.DeepEqual(current, saved) {
			t.Fatalf("rejected save partially changed channel policy: %+v %v", current, err)
		}
	}
	for _, version := range []string{"policy", "image", "response"} {
		t.Run("stale-"+version, func(t *testing.T) {
			stale := update
			nextMedia := mediaPolicy
			nextMedia.Delivery = "FORCE_BASE64"
			nextImages := []media.ImageRule{{Action: "set", Path: "output.geometry", Value: json.RawMessage(`{"mode":"constrained","pixels":{"width":1024,"height":1024}}`)}}
			nextResponse := provider.ResponseRules{Mode: "plugin"}
			stale.Media, stale.ImageRules, stale.ResponseRules = &nextMedia, &nextImages, &nextResponse
			switch version {
			case "policy":
				stale.ExpectedVersion = initial.Version
			case "image":
				stale.ExpectedImageRulesVersion = &initial.ImageRules.Version
			case "response":
				stale.ExpectedResponseRulesVersion = &initial.ResponseRules.Version
			}
			if _, err := repo.SaveChannelPolicy(ctx, stale); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
				t.Fatalf("stale save: %v", err)
			}
			assertUnchanged()
		})
	}
	foreign := update
	foreign.TenantID = newRawULID()
	if _, err := repo.GetChannelPolicy(ctx, foreign.TenantID, channel); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("foreign read: %v", err)
	}
	if _, err := repo.SaveChannelPolicy(ctx, foreign); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("foreign write: %v", err)
	}
	assertUnchanged()
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	before, err := plan.ProviderExecution()
	if err != nil {
		var failure []byte
		if plan.Attempt != nil {
			if readErr := f.pool.QueryRow(ctx, `SELECT failure FROM attempts WHERE id=$1`, plan.Attempt.ID).Scan(&failure); readErr != nil {
				t.Fatal(readErr)
			}
		}
		t.Fatalf("prepare channel policy execution: %v; failure=%s", err, failure)
	}
	if before.ProcessingPolicy.Media.Delivery != "FORCE_URL" || before.ProcessingPolicy.Media.OutputFormat != "PNG" || before.ProcessingPolicy.Media.Storage != "LOCAL" ||
		!reflect.DeepEqual(before.ProcessingPolicy.Request, requestPolicy) || before.ResponseRules != responseRules ||
		plan.Attempt.Route.ImageRules == nil || plan.Attempt.Route.ImageRules.Version != saved.ImageRules.Version {
		t.Fatal("prepared attempt did not freeze the saved channel policy")
	}
	if before.ProcessingPolicy.Media.ReferenceTransport != "AUTO" || before.ProcessingPolicy.Media.ReferenceConversion != nil || before.ProcessingPolicy.Media.ReferenceFormat != "" {
		t.Fatalf("new attempt retained obsolete reference overrides: %+v", before.ProcessingPolicy.Media)
	}
	update.Media = &channelpolicy.Media{ReferenceConversion: &disabled, Delivery: "FORCE_BASE64", OutputFormat: "WEBP", Storage: "S3", OutputFormatMode: "LOCAL", ResponseFormatMode: "LOCAL"}
	update.Request, update.Errors = &channelpolicy.Request{}, &channelpolicy.Errors{}
	update.ImageRules = &[]media.ImageRule{}
	update.ResponseRules = &provider.ResponseRules{Mode: "plugin"}
	if _, err := repo.SaveChannelPolicy(ctx, update); err != nil {
		t.Fatal(err)
	}
	resumed, err := f.module.Prepare(ctx, latestExecutionWork(t, f))
	if err != nil {
		t.Fatal(err)
	}
	after, err := resumed.ProviderExecution()
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Attempt.ID != plan.Attempt.ID {
		t.Fatal("channel edit replaced an existing attempt")
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatal("channel edit changed an existing attempt's frozen execution")
	}
	// JSONB normalizes embedded JSON values; compare their content rather than key order.
	if !jsonEqual(resumed.Attempt.Route.ImageRules, plan.Attempt.Route.ImageRules) {
		t.Fatal("channel edit changed an existing attempt's frozen image rules")
	}
	if _, err := f.pool.Exec(ctx, `UPDATE attempts SET processing_policy_snapshot='{}'::jsonb WHERE id=$1`, plan.Attempt.ID); err == nil {
		t.Fatal("processing policy snapshot is mutable")
	}
}
