package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func imageTemplateExample(t *testing.T, kind string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/examples/image-ir-" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func publishImageExamples(t *testing.T, fixture integrationFixture) {
	publishImageExamplePair(t, fixture, "")
}

func publishImageExamplePair(t *testing.T, fixture integrationFixture, prefix string) {
	t.Helper()
	ctx := t.Context()
	ps, err := NewProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := controlplane.NewProtocolTemplateManager(ps)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := NewClientProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	cm, err := controlplane.NewClientProtocolTemplateManager(cs)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pm.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{Definition: imageTemplateExample(t, prefix+"provider"), Actor: "mock-test"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := cm.CreateDraft(ctx, controlplane.CreateClientProtocolTemplateDraftRequest{Definition: imageTemplateExample(t, prefix+"client"), Actor: "mock-test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pm.Publish(ctx, controlplane.PublishProtocolTemplateRequest{Revision: p.Revision, ExpectedVersion: p.Version, Actor: "mock-test"}); err != nil {
		t.Fatal(err)
	}
	if _, err = cm.Publish(ctx, controlplane.PublishClientProtocolTemplateRequest{Revision: c.Revision, ExpectedVersion: c.Version, Actor: "mock-test"}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishedImageTemplatesExecuteAgainstMockProvider(t *testing.T) {
	for _, tc := range []struct{ source, prefix string }{{"OPENAI", ""}, {"GEMINI", ""}, {"CUSTOM", ""}, {"OPENAI", "enum-"}, {"GEMINI", "enum-"}, {"CUSTOM", "enum-"}} {
		source := tc.source
		revision := "image-text-v1"
		if tc.prefix != "" {
			revision = "image-enum-v1"
		}
		t.Run(tc.prefix+source, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			publishImageExamplePair(t, fixture, tc.prefix)
			if tc.prefix != "" {
				if _, err := fixture.pool.Exec(t.Context(), `UPDATE model_revisions SET capabilities = jsonb_set(jsonb_set(capabilities, '{allowed_qualities}', '["low","high"]'::jsonb), '{allowed_provider_options}', '["seed","output_format"]'::jsonb) WHERE tenant_id = $1`, fixture.tenantID); err != nil {
					t.Fatal(err)
				}
			}
			imageBytes := compositionPNG(t)
			encoded := base64.StdEncoding.EncodeToString(imageBytes)
			var calls atomic.Int32
			supplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Quality string `json:"quality"`
					Format  string `json:"format"`
					Model   string `json:"model_name"`
					Prompt  string `json:"description"`
					Count   *int   `json:"amount"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				// Gemini does not express a final image count. The template must
				// omit the unmapped amount rather than invent one.
				validCount := body.Count != nil && *body.Count == 1
				if source == "GEMINI" {
					validCount = body.Count == nil
				}
				if r.Method != "POST" || r.URL.Path != "/images/generate" || body.Model != "mock-image-model" || body.Prompt != "a paper boat" || !validCount {
					t.Errorf("wrong template request: %s %s %+v", r.Method, r.URL, body)
				}
				if tc.prefix != "" && source != "GEMINI" && (body.Quality != "hd" || body.Format != "png") {
					t.Errorf("published enum mapping not used: %+v", body)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"value": encoded}}})
			}))
			defer supplier.Close()
			keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{ChannelName: "Template", CredentialName: "Mock", Protocol: "CUSTOM", BaseURL: supplier.URL, Secret: "local-mock-only", UpstreamModel: "mock-image-model", AdapterRevision: "custom-json/v1", TemplateRevision: revision})
			handler, engine, resolver := newCompositionRuntime(t, fixture, keyring)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			results := make(chan compositionExecutionResult, 1)
			go func() { results <- executeCompositionJob(ctx, fixture, engine, resolver) }()
			path, body := "/v1/images/generations", `{"model":"image-pro","prompt":"a paper boat","n":1,"response_format":"b64_json"}`
			if source == "GEMINI" {
				path = "/v1beta/models/image-pro:generateContent"
				body = `{"contents":[{"role":"user","parts":[{"text":"a paper boat"}]}]}`
			}
			if source == "CUSTOM" {
				path = "/v1/custom/" + revision + "/jobs"
				body = `{"model":"image-pro","description":"a paper boat","amount":1}`
			}
			if tc.prefix != "" && source != "GEMINI" {
				var fields map[string]any
				_ = json.Unmarshal([]byte(body), &fields)
				if source == "CUSTOM" {
					fields["quality"] = "fine"
					fields["format"] = "png"
				} else {
					fields["quality"] = "high"
					fields["output_format"] = "png"
				}
				raw, _ := json.Marshal(fields)
				body = string(raw)
			}
			request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
			request.Header.Set("Authorization", "Bearer "+fixture.clientToken)
			if source == "GEMINI" {
				request.Header.Set("x-goog-api-key", fixture.clientToken)
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "published-template-mock-"+source)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, request)
			if w.Code != 200 || !strings.Contains(w.Body.String(), encoded) {
				select {
				case result := <-results:
					t.Logf("execution failure: %+v", result)
				default:
				}
				t.Fatalf("converted response=%d %s", w.Code, w.Body)
			}
			select {
			case result := <-results:
				assertCompositionExecution(t, result, "CUSTOM")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			jobID := w.Header().Get("X-Media2API-Job-ID")
			assertIntermediateStored(t, fixture, jobID)
			if calls.Load() != 1 {
				t.Fatalf("supplier calls=%d", calls.Load())
			}
			// The already-published definitions are loaded afresh, not copied from the editor.
			for _, kind := range []string{"client", "provider"} {
				record, err := NewTemplateCatalogRepository(fixture.pool).GetTemplate(ctx, kind, revision)
				if err != nil || record.Status != "PUBLISHED" || record.DraftVersion != nil {
					t.Fatalf("published catalog=%+v %v", record, err)
				}
			}
		})
	}
}

func TestTemplateCatalogLifecycleIsolationAndPagination(t *testing.T) {
	fixture := newIntegrationFixture(t)
	publishImageExamples(t, fixture)
	ctx := t.Context()
	catalog := NewTemplateCatalogRepository(fixture.pool)
	for _, kind := range []string{"client", "provider"} {
		page, err := catalog.ListTemplates(ctx, controlplane.TemplateListQuery{Kind: kind, Status: "PUBLISHED", Limit: 1})
		if err != nil || len(page.Data) != 1 || len(page.Data[0].Definition) != 0 || page.Data[0].Kind != kind {
			t.Fatalf("list=%+v %v", page, err)
		}
		detail, err := catalog.GetTemplate(ctx, kind, "image-text-v1")
		if err != nil || len(detail.Definition) == 0 {
			t.Fatalf("detail=%+v %v", detail, err)
		}
		var definition map[string]json.RawMessage
		if err = json.Unmarshal(detail.Definition, &definition); err != nil {
			t.Fatal(err)
		}
		if (len(definition["request"]) > 0) != (kind == "client") {
			t.Fatalf("mixed client/provider definitions: %s", detail.Definition)
		}
	}
	store, err := NewProtocolTemplateControlRepository(fixture.pool)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controlplane.NewProtocolTemplateManager(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, revision := range []string{"a-template", "z-template"} {
		raw := strings.Replace(string(imageTemplateExample(t, "provider")), "image-text-v1", revision, 1)
		if _, err = manager.CreateDraft(ctx, controlplane.CreateProtocolTemplateDraftRequest{Definition: []byte(raw), Actor: "catalog-test"}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := catalog.ListTemplates(ctx, controlplane.TemplateListQuery{Kind: "provider", Limit: 2})
	if err != nil || len(first.Data) != 2 || first.NextAfter != "image-text-v1" || first.Data[0].Revision != "a-template" {
		t.Fatalf("first page=%+v %v", first, err)
	}
	last, err := catalog.ListTemplates(ctx, controlplane.TemplateListQuery{Kind: "provider", Limit: 2, After: first.NextAfter})
	if err != nil || len(last.Data) != 1 || last.Data[0].Revision != "z-template" || last.NextAfter != "" {
		t.Fatalf("last page=%+v %v", last, err)
	}
	if _, err = manager.Retire(ctx, controlplane.RetireProtocolTemplateRequest{Revision: "image-text-v1", Actor: "catalog-test"}); err != nil {
		t.Fatal(err)
	}
	retired, err := catalog.GetTemplate(ctx, "provider", "image-text-v1")
	if err != nil || retired.Status != "RETIRED" || retired.RetiredAt == nil {
		t.Fatalf("retired state not authoritative: %+v %v", retired, err)
	}
	active, err := catalog.ListTemplates(ctx, controlplane.TemplateListQuery{Kind: "provider", Status: "PUBLISHED"})
	if err != nil || len(active.Data) != 0 {
		t.Fatalf("retired template selectable: %+v %v", active, err)
	}
	if _, err = catalog.GetTemplate(ctx, "client", "a-template"); !errors.Is(err, controlplane.ErrTemplateNotFound) {
		t.Fatalf("kind isolation=%v", err)
	}
	// Directly imported versions from the earlier CLI remain discoverable.
	compiled := testRepositoryTemplate(t, "legacy-import")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fixture.pool.Exec(ctx, `INSERT INTO protocol_templates(revision,definition,checksum_sha256) VALUES($1,$2,$3)`, compiled.Revision(), definition, checksum[:]); err != nil {
		t.Fatal(err)
	}
	legacy, err := catalog.GetTemplate(ctx, "provider", compiled.Revision())
	if err != nil || legacy.Status != "PUBLISHED" || legacy.DraftVersion != nil || len(legacy.Definition) == 0 {
		t.Fatalf("legacy import=%+v %v", legacy, err)
	}
}
