package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider/openai"
)

func TestChannelImageRulesVersionsAndFrozenExecution(t *testing.T) {
	base := newIntegrationFixture(t)
	seedOpenAICompositionRoute(t, base, "http://127.0.0.1:1") // No supplier I/O.
	ctx := context.Background()
	operator, err := NewOperatorRepository(base.pool)
	if err != nil {
		t.Fatal(err)
	}
	var channel string
	if err = base.pool.QueryRow(ctx, `SELECT id FROM channels WHERE tenant_id=$1 AND protocol='OPENAI'`, base.tenantID).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	current, err := operator.GetChannelImageRules(ctx, base.tenantID, channel)
	if err != nil || current.Version != 0 || len(current.Rules) != 0 {
		t.Fatalf("initial: %+v %v", current, err)
	}
	rule := media.ImageRule{Action: "set", Path: "output.geometry", Value: json.RawMessage(`{"mode":"constrained","pixels":{"width":512,"height":512}}`)}
	update := controlplane.ChannelImageRulesUpdate{TenantID: base.tenantID, ChannelID: channel, ExpectedVersion: 0, Rules: []media.ImageRule{rule}, Actor: "integration"}
	current, err = operator.SaveChannelImageRules(ctx, update)
	if err != nil || current.Version != 1 {
		t.Fatalf("publish: %+v %v", current, err)
	}
	if _, err = operator.SaveChannelImageRules(ctx, update); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("conflict: %v", err)
	}
	update.ExpectedVersion = 1
	unchanged, err := operator.SaveChannelImageRules(ctx, update)
	if err != nil || unchanged.Version != 1 {
		t.Fatal("no-op created revision", err)
	}
	if _, err = operator.GetChannelImageRules(ctx, newRawULID(), channel); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatal("tenant leak", err)
	}
	_, err = base.pool.Exec(ctx, `UPDATE channel_image_rule_versions SET rules='[]'::jsonb WHERE channel_id=$1`, channel)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || pgErr.Message != "channel image rule versions are immutable" {
		t.Fatalf("rule history mutation must be rejected by immutability trigger: %v", err)
	}
	command := integrationCommand("channel-image-rules", "frozen geometry")
	command.CanonicalRequest.ProviderOptions = nil
	command.CanonicalRequest.Output.Width, command.CanonicalRequest.Output.Height = 1024, 1024
	if err = command.CanonicalRequest.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	created, err := base.module.CreateJob(ctx, base.client, command)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := NewExecutionRepository(base.pool, ExecutionRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := executionIntegrationFixture{integrationFixture: base, repository: repository, jobID: strings.TrimPrefix(created.Job.ID, "job_"), now: created.Job.UpdatedAt.Add(time.Minute)}
	fixture.work = latestExecutionWork(t, fixture)
	harness := newArtifactIntegrationHarness(t, fixture, nil)
	plan, err := harness.module.Prepare(ctx, fixture.work)
	if err != nil {
		t.Fatal(err)
	}
	before, err := plan.ProviderExecution()
	if err != nil {
		t.Fatal(err)
	}
	if before.Request.Output.Width != 512 || plan.Job.Request.Output.Width != 1024 || before.Request.Output.Count != plan.Job.Request.Output.Count {
		t.Fatal("rule changed wrong request/count")
	}
	update.Rules = []media.ImageRule{}
	if current, err = operator.SaveChannelImageRules(ctx, update); err != nil || current.Version != 2 {
		t.Fatalf("clear: %+v %v", current, err)
	}
	resumed, err := harness.module.Prepare(ctx, latestExecutionWork(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	after, err := resumed.ProviderExecution()
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Attempt.ID != plan.Attempt.ID || resumed.Attempt.Route.ImageRules.Version != 1 || after.Request.Output.Width != 512 {
		t.Fatal("policy update changed frozen attempt")
	}
	wire, err := openai.PreviewImageRequest(after.Request, after.UpstreamModelID)
	if err != nil || !strings.Contains(string(wire), `"size":"512x512"`) {
		t.Fatalf("actual codec lost rule: %s %v", wire, err)
	}
	if _, err = base.pool.Exec(ctx, `UPDATE attempts SET image_rule_snapshot=NULL WHERE id=$1`, plan.Attempt.ID); err == nil {
		t.Fatal("mutable attempt policy")
	}
}

func TestChannelImageRulesCompleteWithEffectiveOutput(t *testing.T) {
	fixture := newIntegrationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := fixture.pool.Exec(ctx, `UPDATE model_revisions SET capabilities=jsonb_set(capabilities,'{allowed_provider_options}','["output_format"]'::jsonb) WHERE tenant_id=$1`, fixture.tenantID); err != nil {
		t.Fatal(err)
	}
	var imageBytes bytes.Buffer
	if err := jpeg.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 512, 512)), nil); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["size"] != "512x512" || body["output_format"] != "jpeg" || body["n"] != float64(1) {
			t.Errorf("effective supplier request: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes.Bytes())}}})
	}))
	defer upstream.Close()
	keyring := seedOpenAICompositionRoute(t, fixture, upstream.URL+"/v1")
	operator, err := NewOperatorRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	var channel string
	if err = fixture.pool.QueryRow(ctx, `SELECT id FROM channels WHERE tenant_id=$1 AND protocol='OPENAI'`, fixture.tenantID).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	_, err = operator.SaveChannelImageRules(ctx, controlplane.ChannelImageRulesUpdate{
		TenantID: fixture.tenantID, ChannelID: channel, Actor: "integration", Rules: []media.ImageRule{
			{Action: "set", Path: "output.geometry", Value: json.RawMessage(`{"mode":"constrained","pixels":{"width":512,"height":512}}`)},
			{Action: "set", Path: "output.media_type", Value: json.RawMessage(`"image/jpeg"`)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
	api := httptest.NewServer(handler)
	defer api.Close()
	done := make(chan compositionExecutionResult, 1)
	go func() { done <- executeCompositionJob(ctx, fixture, engine, resolver) }()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1/images/generations", strings.NewReader(`{"model":"image-pro","prompt":"cat","n":1,"size":"1024x1024","output_format":"png","response_format":"b64_json"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "channel-rules-completion")
	response, err := api.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close completion response: %v", err)
		}
	}()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("completion %d: %s (%v)", response.StatusCode, body, err)
	}
	var rendered struct {
		Data []struct {
			Image []byte `json:"b64_json"`
		} `json:"data"`
	}
	if err = json.Unmarshal(body, &rendered); err != nil || len(rendered.Data) != 1 || !bytes.Equal(rendered.Data[0].Image, imageBytes.Bytes()) {
		t.Fatal("effective image was not delivered", err)
	}
	select {
	case result := <-done:
		assertCompositionExecution(t, result, "OPENAI")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	jobID := response.Header.Get("X-Media2API-Job-ID")
	assertCompositionFacts(t, fixture, jobID, "OPENAI")
	var original []byte
	if err = fixture.pool.QueryRow(ctx, `SELECT canonical_request FROM jobs WHERE tenant_id=$1 AND id=$2`, fixture.tenantID, strings.TrimPrefix(jobID, "job_")).Scan(&original); err != nil {
		t.Fatal(err)
	}
	var admitted media.Request
	if err = json.Unmarshal(original, &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Output.Width != 1024 || admitted.Output.Count != 1 || admitted.ImageContract == nil || admitted.ImageContract.Output.MediaType == nil || *admitted.ImageContract.Output.MediaType != "image/png" {
		t.Fatalf("caller request mutated: %s", original)
	}
}
