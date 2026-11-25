package postgres

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/provider/openai"
)

func TestImageClientsComposeWithMedia2APIProvider(t *testing.T) {
	for _, downstream := range []string{"OPENAI", "MEDIA2API"} {
		for _, asynchronous := range []bool{false, true} {
			name := downstream + "/sync"
			if asynchronous {
				name = downstream + "/async"
			}
			t.Run(name, func(t *testing.T) {
				fixture := newIntegrationFixture(t)
				allowApproximateGeometryFixture(t, fixture)
				if _, err := fixture.pool.Exec(t.Context(), `UPDATE model_revisions SET capabilities=jsonb_set(capabilities,'{allowed_provider_options}','["output_format"]'::jsonb) WHERE tenant_id=$1`, fixture.tenantID); err != nil {
					t.Fatal(err)
				}
				if downstream == "MEDIA2API" {
					selectPlatformImageCompositionKey(t, fixture)
				}
				imageBytes := compositionSizedPNG(t, 1536, 1024)
				var submissions, polls atomic.Int64
				type capturedRequest struct {
					method, path, protocol, authorization, idempotency string
					body                                               map[string]any
					err                                                error
				}
				requests := make(chan capturedRequest, 8)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					captured := capturedRequest{
						method: r.Method, path: r.URL.Path,
						protocol:      r.Header.Get("X-Media2API-Protocol"),
						authorization: r.Header.Get("Authorization"),
						idempotency:   r.Header.Get("Idempotency-Key"),
					}
					if r.Method == http.MethodPost {
						captured.err = json.NewDecoder(r.Body).Decode(&captured.body)
					}
					requests <- captured
					w.Header().Set("Content-Type", "application/json")
					switch r.Method + " " + r.URL.Path {
					case "POST /v1/images/generations":
						submissions.Add(1)
						if asynchronous {
							w.WriteHeader(http.StatusAccepted)
							_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-upstream", "status": "pending"})
							return
						}
					case "GET /v1/images/jobs/job-upstream":
						if !asynchronous {
							w.WriteHeader(http.StatusNotFound)
							return
						}
						if polls.Add(1) == 1 {
							w.WriteHeader(http.StatusAccepted)
							_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-upstream", "status": "pending"})
							return
						}
					default:
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"created": 1,
						"data":    []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(imageBytes)}},
					})
				}))
				defer server.Close()
				keyring := seedCompositionRoute(t, fixture, compositionRouteSeed{
					ChannelName: "Media2API composition", CredentialName: "Local test credential",
					Protocol: "MEDIA2API", BaseURL: server.URL + "/v1", Secret: "test-media2api-key",
					UpstreamModel: "gpt-image-2", AdapterRevision: openai.Media2APIAdapterRevision,
				})
				var run compositionClientRun
				if downstream == "MEDIA2API" {
					run = runPlatformImageComposition(t, fixture, keyring, "media2api-composition", imageBytes)
				} else {
					run = runOpenAIClientComposition(t, fixture, keyring, "media2api-composition", "1536x1024", imageBytes)
				}
				assertCompositionExecution(t, run.Execution, "MEDIA2API")
				assertCompositionFacts(t, fixture, run.JobID, "MEDIA2API")
				assertIntermediateStored(t, fixture, run.JobID)
				wantPolls := int64(0)
				if asynchronous {
					wantPolls = 2
				}
				if submissions.Load() != 1 || polls.Load() != wantPolls {
					t.Fatalf("HTTP lifecycle: submissions=%d polls=%d, want 1/%d", submissions.Load(), polls.Load(), wantPolls)
				}
				var idempotency string
				for i := int64(0); i < 1+wantPolls; i++ {
					select {
					case captured := <-requests:
						if captured.err != nil || captured.protocol != "MEDIA2API" || captured.authorization != "Bearer test-media2api-key" || captured.idempotency == "" {
							t.Fatalf("upstream request identity: %+v", captured)
						}
						if i == 0 {
							idempotency = captured.idempotency
							if captured.method != http.MethodPost || captured.path != "/v1/images/generations" ||
								captured.body["model"] != "gpt-image-2" || captured.body["size"] != "1536x1024" ||
								captured.body["aspect_ratio"] != nil || captured.body["image_size"] != nil {
								t.Fatalf("upstream model mapping or size precedence: %+v", captured)
							}
						} else if captured.method != http.MethodGet || captured.path != "/v1/images/jobs/job-upstream" || captured.idempotency != idempotency {
							t.Fatalf("poll changed frozen task identity: %+v", captured)
						}
					default:
						t.Fatal("missing captured upstream request")
					}
				}
				jobID, err := databaseID(run.JobID, idPrefixJob)
				if err != nil {
					t.Fatal(err)
				}
				var clientProtocol, upstreamProtocol, revision, mappedModel, providerKey string
				var attempts int
				err = fixture.pool.QueryRow(t.Context(), `
SELECT j.client_protocol, a.protocol, a.adapter_revision, a.upstream_model_id, a.provider_idempotency_key,
       (SELECT count(*) FROM attempts WHERE tenant_id=j.tenant_id AND job_id=j.id)
FROM jobs j JOIN attempts a ON a.tenant_id=j.tenant_id AND a.job_id=j.id
WHERE j.tenant_id=$1 AND j.id=$2`, fixture.tenantID, jobID).
					Scan(&clientProtocol, &upstreamProtocol, &revision, &mappedModel, &providerKey, &attempts)
				if err != nil {
					t.Fatal(err)
				}
				if clientProtocol != downstream || upstreamProtocol != "MEDIA2API" || revision != openai.Media2APIAdapterRevision ||
					mappedModel != "gpt-image-2" || providerKey != idempotency || attempts != 1 {
					t.Fatalf("persisted identity: client=%s upstream=%s revision=%s model=%s attempts=%d", clientProtocol, upstreamProtocol, revision, mappedModel, attempts)
				}
			})
		}
	}
}
