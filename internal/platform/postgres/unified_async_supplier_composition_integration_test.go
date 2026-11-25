package postgres

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/provider/unifiedasync"
)

func TestUnifiedAsyncClientComposesWithUnifiedAsyncSupplier(t *testing.T) {
	for _, mode := range []string{"NATIVE", "LOCAL"} {
		t.Run(mode, func(t *testing.T) {
			f := newIntegrationFixture(t)
			png := compositionPNG(t)
			var submits, polls, results atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				checkDelivery := func(value string, present bool) {
					t.Helper()
					if mode == "LOCAL" && present || mode == "NATIVE" && (!present || value != "base64") {
						t.Errorf("%s: delivery=%q present=%t in %s mode", r.URL.Path, value, present, mode)
					}
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/jobs":
					submits.Add(1)
					var req struct{ Output map[string]json.RawMessage }
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					raw, present := req.Output["delivery"]
					var delivery string
					if present {
						if err := json.Unmarshal(raw, &delivery); err != nil {
							t.Error(err)
						}
					}
					checkDelivery(delivery, present)
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "supplier-job", "status": "QUEUED"})
				case "GET /v1/jobs/supplier-job":
					polls.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "supplier-job", "status": "SUCCEEDED"})
				case "GET /v1/jobs/supplier-job/artifacts":
					results.Add(1)
					checkDelivery(r.URL.Query().Get("projection"), r.URL.Query().Has("projection"))
					_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"kind": "OUTPUT", "content_status": "AVAILABLE", "b64_json": base64.StdEncoding.EncodeToString(png)}}})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer up.Close()
			key := seedCompositionRoute(t, f, compositionRouteSeed{ChannelName: "M2A jobs", CredentialName: "test", Protocol: "MEDIA2API", BaseURL: up.URL + "/v1", Secret: "test-key", UpstreamModel: "image", AdapterRevision: unifiedasync.AdapterRevision, ProcessingPolicy: channelpolicy.Policy{Media: channelpolicy.Media{ResponseFormatMode: mode, Delivery: "FORCE_BASE64"}}})
			run := runUnifiedAsyncClientComposition(t, f, key, "async-supplier-composition", png)
			assertCompositionExecution(t, run.Execution, "MEDIA2API")
			if submits.Load() != 1 || polls.Load() != 1 || results.Load() != 1 {
				t.Fatalf("submit=%d poll=%d results=%d", submits.Load(), polls.Load(), results.Load())
			}
		})
	}
}
